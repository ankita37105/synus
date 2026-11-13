#!/bin/bash
# Tests for synus-broker. Runs unprivileged on Linux (WSL is fine): apt-get, systemctl, nginx, certbot
# and ufw are replaced by a fake that records its arguments, and every path lives in a temp dir.
#   bash deploy/node/broker/test-broker.sh
# shellcheck disable=SC2015
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
BROKER="$HERE/synus-broker"
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT

SPOOL="$T/spool"; STATE="$T/state"; MANAGED="$T/managed"; NGX="$T/nginx-etc"; SYSD="$T/systemd"
mkdir -p "$SPOOL"/{new,requests,approvals,responses} "$STATE" "$MANAGED/systemd" "$NGX"/{sites-available,sites-enabled} "$SYSD"
CALLS="$T/calls"
cat > "$T/fake" <<EOF
#!/bin/sh
echo "\$(basename "\$0") \$*" >> "$CALLS"
if [ -f "$T/fail-\$(basename "\$0")" ]; then echo "simulated failure"; exit 1; fi
case " \$* " in *" -s "*) if [ -f "$T/simout" ]; then cat "$T/simout"; exit 0; fi ;; esac
echo "ok from \$(basename "\$0")"
EOF
chmod +x "$T/fake"
for c in apt-get systemctl nginx certbot ufw; do ln -s "$T/fake" "$T/$c"; done

ME="$(id -un)"
export SYNUS_BROKER_SPOOL="$SPOOL" SYNUS_BROKER_STATE="$STATE" SYNUS_BROKER_CLIENT="$ME"
export SYNUS_BROKER_MANAGED="$MANAGED" SYNUS_BROKER_NGINX_DIR="$NGX" SYNUS_BROKER_SYSTEMD_DIR="$SYSD"
export SYNUS_BROKER_APT_GET="$T/apt-get" SYNUS_BROKER_SYSTEMCTL="$T/systemctl" SYNUS_BROKER_NGINX="$T/nginx"
export SYNUS_BROKER_CERTBOT="$T/certbot" SYNUS_BROKER_UFW="$T/ufw" SYNUS_BROKER_APP_USER=synus

PASS=0; FAIL=0
ok()   { PASS=$((PASS + 1)); printf 'ok   %s\n' "$1"; }
bad()  { FAIL=$((FAIL + 1)); printf 'FAIL %s\n' "$1"; [ -z "${2:-}" ] || printf '     %s\n' "$2"; }

N=0
A=0
nid() { N=$((N + 1)); id="$(printf "r%015d" "$N")"; }
napr() { A=$((A + 1)); apr="$(printf "apr%028d" "$A")"; }

# body <id> <verb> [args...]: canonical request lines (DATA env = raw content to base64)
body() {
  local id="$1" verb="$2"; shift 2
  printf 'synus-broker-request v1\nid=%s\nverb=%s\n' "$id" "$verb"
  local a; for a in "$@"; do printf 'arg=%s\n' "$a"; done
  if [ -n "${DATA+x}" ]; then printf 'data=%s\n' "$(printf '%s' "$DATA" | base64 -w0)"; fi
}
# grant <approval> <id> <sha> [expires] [ref]
grant() {
  printf 'synus-broker-approval v1\nrequest_id=%s\nrequest_sha256=%s\nexpires=%s\nref=%s\n' \
    "$2" "$3" "${4:-$(( $(date +%s) + 600 ))}" "${5:-task-1:apr-1}" > "$SPOOL/approvals/$1"
}
# submit <id> <verb> [args...]: approved request (what the link writes)
submit() {
  local id="$1"; napr
  body "$@" > "$T/body"
  grant "$apr" "$id" "$(sha256sum < "$T/body" | cut -c1-64)"
  { cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"
  LAST_APR="$apr"
}
run() { : > "$CALLS"; bash "$BROKER" > "$T/journal" 2>&1 || { echo "broker exited non-zero:"; cat "$T/journal"; return 1; }; }
field() { sed -n "s/^$2=//p" "$SPOOL/responses/$1.result"; }
expect() { # expect <name> <id> <status> <code>
  local s c
  if [ ! -f "$SPOOL/responses/$2.result" ]; then bad "$1" "no result"; return; fi
  s="$(field "$2" status)"; c="$(field "$2" code)"
  if [ "$s" = "$3" ] && [ "$c" = "$4" ]; then ok "$1"; else bad "$1" "got status=$s code=$c ($(field "$2" message)), want $3/$4"; fi
}
no_calls() { if [ -s "$CALLS" ]; then bad "$1" "commands ran: $(tr '\n' ';' < "$CALLS")"; else ok "$1"; fi; }

# ---- the canonical form matches the link (privileged_test.go TestPrivCanonicalGolden) ----
got="$(body r0123456789abcdef apt.install nginx curl | sha256sum | cut -c1-64)"
[ "$got" = 34545c276b215f94329d7cfd7636a524deb3671933e42cb01463af304416d577 ] && ok "canonical digest matches the link" || bad "canonical digest" "$got"

# ---- allowed and approved ----
nid; submit "$id" apt.install nginx curl; run
expect "approved apt.install runs" "$id" ok ok
grep -q "^apt-get .*install --no-install-recommends nginx curl$" "$CALLS" && ok "apt-get got the packages" || bad "apt-get args" "$(cat "$CALLS")"
grep -q "id=$id .*verb=apt.install args=\[nginx curl\] status=ok" "$T/journal" && ok "audit line in the journal" || bad "audit line" "$(cat "$T/journal")"
grep -q "ref=task-1:apr-1" "$T/journal" && ok "audit line names the chat approval" || bad "audit ref"
[ -z "$(ls -A "$SPOOL/requests")" ] && [ -z "$(ls -A "$SPOOL/approvals")" ] && ok "request and grant consumed" || bad "spool not drained"
grep -q "ok from apt-get" "$SPOOL/responses/$id.out" && ok "output tail returned" || bad "output tail"

# ---- replay: same request and approval id again ----
cp "$T/body" "$T/replay"; { cat "$T/replay"; printf 'approval=%s\n' "$LAST_APR"; } > "$SPOOL/requests/$id.req"
grant "$LAST_APR" "$id" "$(sha256sum < "$T/replay" | cut -c1-64)"
run; expect "replayed approval is refused" "$id" refused approval_reused; no_calls "replay ran nothing"

# ---- verbs outside the allowlist ----
for v in shell sudo apt.purge systemctl.mask file.read 'apt.install;id'; do
  nid; submit "$id" "$v" x; run
  expect "verb '$v' refused" "$id" refused verb_not_allowed
done
no_calls "non-allowlisted verbs ran nothing"

# ---- missing / broken approvals ----
nid; body "$id" apt.install nginx > "$SPOOL/requests/$id.req"; run
expect "request without approval line" "$id" refused approval_missing; no_calls "no approval: nothing ran"

nid; napr; { body "$id" apt.install nginx; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "approval id without a grant" "$id" refused approval_missing; no_calls "no grant: nothing ran"

nid; napr; body "$id" apt.install nginx > "$T/body"
grant "$apr" "$id" "$(sha256sum < "$T/body" | cut -c1-64)"
{ body "$id" apt.install nginx openssh-server; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "request changed after approval" "$id" refused approval_mismatch; no_calls "changed request: nothing ran"

nid; other=$id; nid; napr; body "$id" apt.update > "$T/body"
grant "$apr" "$other" "$(sha256sum < "$T/body" | cut -c1-64)"
{ cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "grant for another request" "$id" refused approval_mismatch

nid; napr; body "$id" apt.update > "$T/body"
grant "$apr" "$id" "$(sha256sum < "$T/body" | cut -c1-64)" "$(( $(date +%s) - 5 ))"
{ cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "expired grant" "$id" refused approval_expired

nid; napr; body "$id" apt.update > "$T/body"
grant "$apr" "$id" "$(sha256sum < "$T/body" | cut -c1-64)" "$(( $(date +%s) + 86400 ))"
{ cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "grant valid too far ahead" "$id" refused approval_invalid

nid; napr; body "$id" apt.update > "$T/body"
printf 'synus-broker-approval v1\nrequest_id=%s\nrequest_sha256=%s\nexpires=%s\n' "$id" "$(sha256sum < "$T/body" | cut -c1-64)" "$(( $(date +%s) + 60 ))" > "$SPOOL/approvals/$apr"
{ cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "grant without chat reference" "$id" refused approval_invalid

nid; napr; body "$id" apt.update > "$T/body"
grant "$apr" "$id" "$(sha256sum < "$T/body" | cut -c1-64)"
mv "$SPOOL/approvals/$apr" "$T/realgrant"; ln -s "$T/realgrant" "$SPOOL/approvals/$apr"
{ cat "$T/body"; printf 'approval=%s\n' "$apr"; } > "$SPOOL/requests/$id.req"; run
expect "grant that is a symlink" "$id" refused approval_missing

nid; napr; { body "$id" apt.update; printf 'approval=%s\n' "$apr"; body "$id" apt.update | tail -n +3; } > "$SPOOL/requests/$id.req"; run
expect "approval not on the last line" "$id" refused bad_request
no_calls "broken approvals ran nothing"

# ---- malformed requests ----
nid; printf 'synus-broker-request v1\nid=%s\nverb=apt.update\nshell=id\napproval=%s\n' "$id" "$apr" > "$SPOOL/requests/$id.req"; run
expect "unknown line" "$id" refused bad_request
nid; printf 'synus-broker-request v1\nid=someoneelse1\nverb=apt.update\napproval=%s\n' "$apr" > "$SPOOL/requests/$id.req"; run
expect "id does not match file name" "$id" refused bad_request
nid; submit "$id" apt.update; printf 'trailing' >> "$SPOOL/requests/$id.req"; run
expect "no final newline" "$id" refused bad_request
printf 'x\n' > "$SPOOL/requests/BAD NAME"; run
[ ! -e "$SPOOL/requests/BAD NAME" ] && grep -q "code=bad_name" "$T/journal" && ok "badly named file removed" || bad "bad name"
nid; ln -s /etc/passwd "$SPOOL/requests/$id.req"; run
expect "request that is a symlink" "$id" refused not_regular
no_calls "malformed requests ran nothing"

# ---- argument checks behind an approval ----
check_refused() { # check_refused <name> <code> <verb> args...
  local name="$1" code="$2"; shift 2
  nid; submit "$id" "$@"; run; expect "$name" "$id" refused "$code"
}
check_refused "apt option injection" bad_package apt.install -oAPT::Update::Pre-Invoke::=id
check_refused "apt local .deb" bad_package apt.install ./x.deb
check_refused "apt.remove protected" protected_package apt.remove openssh-server
check_refused "apt.remove kernel" protected_package apt.remove linux-image-6.8.0-generic
# A harmless package whose removal would also remove a protected one (apt prints "Remv" lines).
printf 'Reading package lists...
Remv foo [1.0]
Remv openssh-server:amd64 [1:9.6]
' > "$T/simout"
check_refused "apt.remove dependant protected package" protected_package apt.remove foo
grep -q "^apt-get -s " "$CALLS" && ! grep -q "^apt-get -y" "$CALLS" && ok "simulated, never removed" || bad "simulation" "$(cat "$CALLS")"
printf 'Reading package lists...
Remv foo [1.0]
Remv libfoo1:amd64 [1.0]
' > "$T/simout"
nid; submit "$id" apt.remove foo; run
expect "apt.remove with safe dependants runs" "$id" ok ok
grep -q "^apt-get .*remove foo$" "$CALLS" && ok "remove ran after a clean simulation" || bad "remove args" "$(cat "$CALLS")"
rm -f "$T/simout"
check_refused "apt.update with args" bad_args apt.update x
check_refused "apt trailing - (apt would remove it)" bad_package apt.install openssh-server-
check_refused "certbot email starting with -" bad_email certbot.cert app.example.com -x@example.com
check_refused "systemctl on ssh" unit_not_allowed systemctl.stop ssh.service
check_refused "systemctl on synus-link" unit_not_allowed systemctl.stop synus-link.service
check_refused "systemctl on synus-broker" unit_not_allowed systemctl.restart synus-broker.service
check_refused "systemctl path in unit" unit_not_allowed systemctl.start ../../x.service
check_refused "managed unit file missing" unit_missing systemctl.start synus-managed-nope.service
check_refused "certbot wildcard" bad_domain certbot.cert '*.example.com'
check_refused "certbot bad email" bad_email certbot.cert example.com 'a b@example.com'
check_refused "ufw deny ssh" protected_port ufw.deny 22
check_refused "ufw port 0" bad_port ufw.allow 0
check_refused "ufw port range" bad_port ufw.allow 1000:2000
check_refused "file traversal" bad_path file.write ../../etc/shadow
check_refused "file absolute" bad_path file.write /etc/shadow
check_refused "file hidden component" bad_path file.write a/.ssh
check_refused "file without data" bad_args file.write a.txt
check_refused "nginx site traversal" bad_site nginx.site ../x
no_calls "refused arguments ran nothing"

# ---- systemctl ----
nid; submit "$id" systemctl.restart nginx.service; run
expect "systemctl on allowlisted unit" "$id" ok ok
grep -q "^systemctl restart -- nginx.service$" "$CALLS" && ok "systemctl args" || bad "systemctl args" "$(cat "$CALLS")"
nid; submit "$id" systemctl.status php8.3-fpm.service; run
expect "systemctl status pattern unit" "$id" ok ok

unit() { printf '%s\n' "$@" > "$MANAGED/systemd/synus-managed-app.service"; }
unit '[Unit]' 'Description=app' '[Service]' 'User=synus' 'ExecStart=/home/synus/app/run' '[Install]' 'WantedBy=multi-user.target'
nid; submit "$id" systemctl.enable synus-managed-app.service; run
expect "managed unit enabled" "$id" ok ok
[ -f "$SYSD/synus-managed-app.service" ] && grep -q "^systemctl daemon-reload" "$CALLS" && ok "managed unit installed + daemon-reload" || bad "managed unit install"
for u in "User=root" "User=synus-link" ""; do
  unit '[Service]' "$u" 'ExecStart=/bin/true'
  check_refused "managed unit with '${u:-no User=}'" unit_runs_as_root systemctl.start synus-managed-app.service
done
unit '[Service]' 'User=synus' 'ExecStart=+/bin/sh -c id'
check_refused "managed unit + prefix" unit_privileged_exec systemctl.start synus-managed-app.service
unit '[Service]' 'User=synus' 'ExecStartPre=-!/bin/sh' 'ExecStart=/bin/true'
check_refused "managed unit ! prefix" unit_privileged_exec systemctl.start synus-managed-app.service
for d in 'BindPaths=/tmp/x:/etc/sudoers' 'LoadCredential=k:/etc/shadow' 'StandardOutput=file:/etc/passwd' \
         'EnvironmentFile=/etc/shadow' 'AmbientCapabilities=CAP_SYS_ADMIN' 'PermissionsStartOnly=true' 'SupplementaryGroups=sudo'; do
  unit '[Service]' 'User=synus' "$d" 'ExecStart=/bin/true'
  check_refused "managed unit '${d%%=*}'" unit_directive_not_allowed systemctl.start synus-managed-app.service
done
unit '[Service]' 'User=synus' 'Group=shadow' 'ExecStart=/bin/true'
check_refused "managed unit Group=shadow" unit_runs_as_root systemctl.start synus-managed-app.service
unit '[Service]' 'User=synus' "ExecStart=/bin/true \\" 'BindPaths=/x:/etc'
check_refused "managed unit line continuation" unit_invalid systemctl.start synus-managed-app.service
unit '[Service]' 'User=synus' 'ExecStart=/bin/true' '[X-Other]' 'Foo=bar'
check_refused "managed unit other section" unit_invalid systemctl.start synus-managed-app.service

# ---- nginx ----
DATA=$'server {\n  listen 80;\n  server_name example.com;\n  include snippets/ssl.conf;\n  access_log /var/log/nginx/example.log;\n  location / { proxy_pass http://127.0.0.1:3000; }\n}\n'
nid; submit "$id" nginx.site example.com; run
expect "nginx site published" "$id" ok ok
[ -L "$NGX/sites-enabled/synus-example.com.conf" ] && grep -q "server_name example.com" "$NGX/sites-available/synus-example.com.conf" && ok "site file + enabled link" || bad "nginx files"
grep -q "^nginx -t$" "$CALLS" && grep -q "^systemctl reload-or-restart nginx.service$" "$CALLS" && ok "nginx -t then reload" || bad "nginx calls" "$(cat "$CALLS")"
DATA=$'server { listen 80; broken }\n'; touch "$T/fail-nginx"
nid; submit "$id" nginx.site example.com; run; rm -f "$T/fail-nginx"
expect "nginx -t failure reported" "$id" failed nginx_test_failed
grep -q "server_name example.com" "$NGX/sites-available/synus-example.com.conf" && ok "previous site restored" || bad "restore"
grep -q "reload" "$CALLS" && bad "reload after failed test" || ok "no reload after failed test"
for c in 'user root;' 'load_module /tmp/x.so;' 'include /etc/shadow;' 'include ../../etc/shadow;' \
         'access_log /etc/sudoers.d/x;' 'error_log /etc/passwd;' 'client_body_temp_path /etc/x;' \
         'proxy_cache_path /etc/y keys_zone=a:1m;' '"access_log" /etc/x;' 'server { include /root/.ssh/id_rsa; }' \
         'content_by_lua_block { os.execute("id") }' 'js_import /tmp/x.js;'; do
  DATA="$c"$'\n'
  nid; submit "$id" nginx.site evil; run
  s="$(field "$id" status)"; cde="$(field "$id" code)"
  if [ "$s" = refused ] && [[ "$cde" == nginx_* ]]; then ok "nginx refuses: $c"; else bad "nginx refuses: $c" "got $s/$cde"; fi
done
unset DATA
[ ! -e "$NGX/sites-available/synus-evil.conf" ] && ok "no refused site was written" || bad "refused site written"
nid; submit "$id" nginx.site_remove example.com; run
expect "nginx site removed" "$id" ok ok
[ ! -e "$NGX/sites-available/synus-example.com.conf" ] && [ ! -L "$NGX/sites-enabled/synus-example.com.conf" ] && ok "site files gone" || bad "site remove"

# ---- certbot / ufw ----
nid; submit "$id" certbot.cert app.example.com me@example.com; run
expect "certbot for a domain" "$id" ok ok
grep -q "^certbot --nginx --non-interactive --agree-tos -m me@example.com -d app.example.com$" "$CALLS" && ok "certbot args" || bad "certbot args" "$(cat "$CALLS")"
nid; submit "$id" ufw.allow 0443 tcp; run
expect "ufw allow" "$id" ok ok
grep -q "^ufw allow 443/tcp$" "$CALLS" && ok "ufw args" || bad "ufw args" "$(cat "$CALLS")"
touch "$T/fail-ufw"; nid; submit "$id" ufw.deny 8080; run; rm -f "$T/fail-ufw"
expect "command failure reported" "$id" failed command_failed
[ "$(field "$id" exit)" = 1 ] && ok "exit code reported" || bad "exit code"

# ---- files under /etc/synus-managed ----
DATA=$'KEY=value\n'; nid; submit "$id" file.write app/config.env 0600; run; unset DATA
expect "file.write" "$id" ok ok
[ "$(cat "$MANAGED/app/config.env")" = KEY=value ] && [ "$(stat -c %a "$MANAGED/app/config.env")" = 600 ] && ok "file content and mode" || bad "file content/mode"
ln -s /etc "$MANAGED/link"
DATA=x; nid; submit "$id" file.write link/passwd; run; unset DATA
expect "symlink component refused" "$id" refused symlink_in_path
nid; submit "$id" file.remove app/config.env; run
expect "file.remove" "$id" ok ok
[ ! -e "$MANAGED/app/config.env" ] && ok "file removed" || bad "file remove"

# ---- results are readable by the client only through the responses dir ----
[ "$(stat -c %a "$SPOOL/responses/$id.result")" = 640 ] && ok "result mode 0640" || bad "result mode"
[ -z "$(ls -A "$STATE/work")" ] && ok "work dir cleaned" || bad "work dir" "$(ls -A "$STATE/work")"

# ---- install.sh embeds exactly what render-install-section.sh prints ----
INSTALL_SH="$HERE/../install.sh"
if [ -f "$INSTALL_SH" ]; then
  want="$(bash "$HERE/render-install-section.sh" | sha256sum | cut -c1-64)"
  have="$(sed -n '/^# --- broker (U21) ---$/,/^# --- end broker (U21) ---$/p' "$INSTALL_SH" | sha256sum | cut -c1-64)"
  [ "$want" = "$have" ] && ok "install.sh broker section is current" || bad "install.sh broker section is stale" "run render-install-section.sh and replace the block"
fi

echo
echo "passed: $PASS  failed: $FAIL"
[ "$FAIL" -eq 0 ]
