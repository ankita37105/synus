#!/usr/bin/env bash
# check-vps.sh - acceptance checks for the Synus node installer on a REAL systemd host (or WSL).
#
# One script, run from your own machine. It ships itself to the target over ssh (or wsl.exe, or runs
# locally) and prints one line per check:
#
#   PASS  [group] what was checked
#   FAIL  [group] what was checked -- the reason
#   SKIP  [group] what was not checked -- why
#
# Exit code = number of FAIL lines (capped at 255); 0 means every check that ran passed.
# Groups run in this order (use --only / --skip to pick):
#   install  units  vault  dirs  update  reboot  repair  uninstall
#
# Target (pick one):
#   --host H [--user U] [--key FILE] [--port N]   a VPS over ssh (U defaults to root; non-root needs passwordless sudo)
#   --wsl [DISTRO]                                 WSL distro through wsl.exe as root (default Ubuntu-24.04, systemd on)
#   --local                                        this machine (you are root, or have sudo -n)
#   (nothing given: --wsl)
#
# Install source (needed by the install and repair groups):
#   --hub URL              the Synus hub, e.g. https://synus.example.com
#   SYNUS_JOIN_TOKEN=...   env var, never an argument (it would show up in ps). Only used by `install`.
#   --installer FILE       use this install.sh (copied to the host) instead of curl-ing HUB/install.sh
#   --old-installer FILE   an older install.sh; `repair` first installs that over the current install, then
#                          upgrades with the current one (git show <old-commit>:deploy/node/install.sh > old.sh)
#   --install-args "..."   extra installer flags, e.g. "--insecure-dev" (http://localhost hub) or "--no-swap"
#
# Safety: install / repair / uninstall change the host (uninstall runs --purge: it deletes the synus users,
# /home/synus and the install log). Use a throw-away VPS. Non-WSL, non-local targets need --yes.
#   --no-uninstall         keep the install at the end (skips the uninstall group)
#   --no-reboot            skip the reboot group (it reboots the target; --local never reboots)
#
# Thresholds (env, systemd-analyze security exposure, lower is safer; calibrate on your distro):
#   VPS_MAX_EXPOSURE_LINK=4.5  VPS_MAX_EXPOSURE_VAULTD=4.5  VPS_MAX_EXPOSURE_AGENT=8.5
#   VPS_REBOOT_TIMEOUT=480 (s)  VPS_SWAP_TIMEOUT=150 (s)
#
# Logs: tests/vps/.last-run/check-vps-<timestamp>.log (git-ignored). Secrets are never printed.
# ------------------------------------------------------------------------------------------------------------
set -u

# ================================================================================================
# REMOTE HALF: these functions run ON THE TARGET, as root, from `bash -s -- __remote GROUP`.
# They print machine lines (tab separated): @@PASS name | @@FAIL name reason | @@SKIP name reason | @@INFO text
# ================================================================================================
PFX=""
GRP=""
R_pass() { printf '@@PASS\t%s\n' "$PFX$1"; }
R_fail() { printf '@@FAIL\t%s\t%s\n' "$PFX$1" "${2:-}"; }
R_skip() { printf '@@SKIP\t%s\t%s\n' "$PFX$1" "${2:-}"; }
R_info() { printf '@@INFO\t%s\n' "$*"; }
# ck NAME WHY cmd...  : PASS when cmd exits 0, else FAIL with WHY plus the first bit of its output.
ck() {
  local n="$1" w="$2" o; shift 2
  if o="$("$@" 2>&1)"; then R_pass "$n"
  else R_fail "$n" "$w${o:+ ($(printf '%s' "$o" | head -c 220 | tr '\n\t' '  '))}"; fi
}
as() { local u="$1"; shift; runuser -u "$u" -- "$@"; }
sd_prop() { systemctl show -p "$2" --value "$1" 2>/dev/null; }
unit_active() { local s; s="$(systemctl is-active "$1" 2>&1)"; [ "$s" = active ] || { echo "is-active=$s"; return 1; }; }
unit_enabled() { local s; s="$(systemctl is-enabled "$1" 2>&1)"; case "$s" in enabled|enabled-runtime) ;; *) echo "is-enabled=$s"; return 1 ;; esac; }
unit_gone() { # no unit file and not loaded
  local s; s="$(systemctl list-unit-files "$1" --no-legend --no-pager 2>/dev/null)"
  [ -z "$s" ] || { echo "still listed: $s"; return 1; }
}
stat_is() { local got; got="$(stat -c '%a %U:%G' "$1" 2>&1)"; [ "$got" = "$2" ] || { echo "$1 is [$got], want [$2]"; return 1; }; }
not() { ! "$@"; }
in_group() { id -nG "$1" 2>/dev/null | tr ' ' '\n' | grep -qx "$2"; }
user_shell_nologin() { case "$(getent passwd "$1" | cut -d: -f7)" in */nologin|*/false) ;; *) echo "shell=$(getent passwd "$1" | cut -d: -f7)"; return 1 ;; esac; }
pw_locked() { local s; s="$(passwd -S "$1" 2>&1 | awk '{print $2}')"; case "$s" in L|LK) ;; *) echo "passwd status=$s"; return 1 ;; esac; }
file_lacks() { # file_lacks FILE STRING : file exists and does not contain STRING
  [ -f "$1" ] || { echo "$1 missing"; return 1; }
  ! grep -qF -- "$2" "$1" || { echo "found the string in $1"; return 1; }
}
agent_health() { curl -fsS --max-time 4 http://127.0.0.1:8650/health >/dev/null 2>&1; }
wait_for() { # wait_for SECONDS cmd... : poll every 2 s
  local t="$1" i=0; shift
  while [ "$i" -lt "$t" ]; do "$@" >/dev/null 2>&1 && return 0; sleep 2; i=$((i + 2)); done
  return 1
}
link_sha() { sha256sum /usr/local/bin/synus-link 2>/dev/null | cut -d' ' -f1; }
link_ok_matches() { # the connected link writes the sha256 of its own executable to ctl/link-ok
  local f=/var/lib/synus-link/ctl/link-ok
  [ -s "$f" ] || { echo "$f missing or empty (link not connected to the hub?)"; return 1; }
  [ "$(head -c 200 "$f" | tr -d ' \r\n')" = "$(link_sha)" ] || { echo "link-ok does not hold the sha256 of /usr/local/bin/synus-link"; return 1; }
}
# The node key lives in the link state dir; without SYNUS_LINK_STATE the CLI looks in $HOME/.synus/link and finds nothing.
fingerprint() { as synus-link env HOME=/var/lib/synus-link SYNUS_LINK_STATE=/var/lib/synus-link /usr/local/bin/synus-link pubkey --fingerprint 2>/dev/null | tr -d '\r' | tail -n1; }
node_token_hash() { jq -r '.node_token // empty' /var/lib/synus-link/state.json 2>/dev/null | sha256sum | cut -c1-16; }
hub_from_state() { jq -r '.hub_url // empty' /var/lib/synus-link/state.json 2>/dev/null | sed 's#/*$##'; }

# harden UNIT "Prop=value ..." : every directive must read back from systemd as expected (one result line).
harden() {
  local u="$1" spec="$2" bad="" kv got
  for kv in $spec; do
    got="$(sd_prop "$u" "${kv%%=*}")"
    [ "$got" = "${kv#*=}" ] || bad="$bad ${kv%%=*}(got '${got}', want '${kv#*=}')"
  done
  if [ -z "$bad" ]; then R_pass "$u hardening directives in effect"; else R_fail "$u hardening directives in effect" "weakened:$bad"; fi
}
# exposure UNIT MAX : systemd-analyze security overall exposure must be <= MAX.
exposure() {
  local u="$1" max="$2" s
  command -v systemd-analyze >/dev/null 2>&1 || { R_skip "$u exposure score" "systemd-analyze not installed"; return; }
  s="$(systemd-analyze security --no-pager "$u" 2>/dev/null | grep -oE 'Overall exposure level for [^:]+: [0-9.]+' | grep -oE '[0-9.]+$' | head -n1)"
  [ -n "$s" ] || { R_skip "$u exposure score" "systemd-analyze security gave no score (systemd too old?)"; return; }
  if awk -v a="$s" -v b="$max" 'BEGIN{exit !(a+0 <= b+0)}'; then R_pass "$u exposure score $s <= $max"
  else R_fail "$u exposure score $s <= $max" "sandbox weaker than expected; run: systemd-analyze security $u"; fi
}
exposure_info() {
  local s; command -v systemd-analyze >/dev/null 2>&1 || return 0
  s="$(systemd-analyze security --no-pager "$1" 2>/dev/null | grep -oE 'Overall exposure level for [^:]+: [0-9.]+' | grep -oE '[0-9.]+$' | head -n1)"
  [ -z "$s" ] || R_info "$1 exposure score $s (not gated: $2)"
}
main_user() { local p; p="$(sd_prop "$1" MainPID)"; [ -n "$p" ] && [ "$p" != 0 ] && ps -o user= -p "$p" 2>/dev/null | tr -d ' '; }
runs_as() { local got; got="$(main_user "$1")"; [ "$got" = "$2" ] || { echo "main process runs as '$got', want '$2'"; return 1; }; }
agent_loopback_only() {
  local l; l="$(ss -H -ltn 'sport = :8650' 2>/dev/null | awk '{print $4}')"
  [ -n "$l" ] || { echo "nothing listens on :8650"; return 1; }
  printf '%s\n' "$l" | grep -qvE '^(127\.0\.0\.1|\[::1\]):8650$' && { echo "agent listens beyond loopback: $(echo $l)"; return 1; }
  return 0
}

# ---- group: install ------------------------------------------------------------------------------
g_install() {
  local hub="${VPS_HUB:-}" out=/var/tmp/vps-install.out rc args="${VPS_INSTALL_ARGS:-}" proto='=https'
  R_info "host: $(. /etc/os-release 2>/dev/null; echo "${PRETTY_NAME:-unknown}") $(uname -m), systemd $(systemctl --version 2>/dev/null | head -n1 | awk '{print $2}')"
  ck "host runs systemd as PID 1" "systemctl cannot talk to systemd" sh -c 'test -d /run/systemd/system'
  if [ -n "${SYNUS_JOIN_TOKEN:-}" ] && [ -n "$hub" ]; then
    case "$args" in *--insecure-dev*) proto='=https,http' ;; esac
    R_info "running the one-line install against $hub (a few minutes; output kept in $out on the host)"
    if [ -f /root/.synus-vps-installer.sh ]; then
      # shellcheck disable=SC2086
      bash /root/.synus-vps-installer.sh --hub "$hub" $args >"$out" 2>&1; rc=$?
    else
      # shellcheck disable=SC2086
      curl -fsSL --proto "$proto" "$hub/install.sh" | bash -s -- --hub "$hub" $args >"$out" 2>&1; rc=${PIPESTATUS[1]}
    fi
    [ "$rc" = 0 ] && R_pass "one-line install exits 0" || R_fail "one-line install exits 0" \
      "exit $rc: $(grep -h 'SYNUS_ERROR' "$out" | tail -n1 | head -c 300) | last: $(tail -n2 "$out" | tr '\n' ' ' | head -c 300)"
    ck "installer reported SYNUS_PHASE done" "never reached the done phase" grep -q 'SYNUS_PHASE done' "$out"
    ck "installer printed the node key fingerprint" "no fingerprint block" grep -q 'Node key fingerprint' "$out"
    ck "join token is not in installer output" "token leaked into the output" not grep -qF -- "$SYNUS_JOIN_TOKEN" "$out"
    ck "join token is not in /var/log/synus-install.log" "token leaked into the install log" file_lacks /var/log/synus-install.log "$SYNUS_JOIN_TOKEN"
    rm -f "$out"
  elif [ -s /var/lib/synus-link/state.json ] && [ -x /usr/local/bin/synus-link ]; then
    R_skip "one-line install" "no VPS_HUB / SYNUS_JOIN_TOKEN given; checking the existing install"
  else
    R_fail "one-line install" "nothing is installed and no --hub plus SYNUS_JOIN_TOKEN was given"
    return
  fi
  ck "install log exists, root only (0600)" "log missing or readable by others" stat_is /var/log/synus-install.log "600 root:root"
  ck "synus CLI is installed and 'synus status' works" "operator CLI broken" synus status
  ck "synus-link, synus-vaultd and helper binaries are root-owned" "wrong owner/mode" sh -c '
    for f in /usr/local/bin/synus-link /usr/local/sbin/synus-broker /usr/local/sbin/synus-link-swap /usr/local/sbin/synus-uninstall; do
      [ "$(stat -c "%a %U" "$f")" = "755 root" ] || { echo "$f: $(stat -c "%a %U" "$f" 2>&1)"; exit 1; }; done'
  ck "synus-vaultd/-secrets/-priv are symlinks to synus-link" "dispatch-by-name links missing" sh -c '
    for n in synus-vaultd synus-secrets synus-priv synus-delegate synus-send-file; do
      [ "$(readlink /usr/local/bin/$n)" = /usr/local/bin/synus-link ] || { echo "$n -> $(readlink /usr/local/bin/$n)"; exit 1; }; done'
  ck "broker script passes bash -n" "syntax error in /usr/local/sbin/synus-broker" bash -n /usr/local/sbin/synus-broker
}

# ---- group: units (active + hardened) ------------------------------------------------------------
g_units() {
  local u p
  for u in synus-link.service synus-vaultd.service synus-agent.service; do
    ck "$u active" "not running (journalctl -u ${u%.service})" unit_active "$u"
    ck "$u enabled (starts at boot)" "not enabled" unit_enabled "$u"
  done
  for p in synus-broker.path synus-apply.path synus-agent-restart.path synus-agent-stop.path synus-host-uninstall.path synus-link-swap.path; do
    ck "$p enabled and active" "path unit not watching" sh -c "systemctl is-enabled $p | grep -qx enabled && systemctl is-active $p | grep -qx active"
  done
  ck "synus-vault-exec.socket enabled and active (approved commands)" "socket unit not listening" sh -c "systemctl is-enabled synus-vault-exec.socket | grep -qx enabled && systemctl is-active synus-vault-exec.socket | grep -qx active"
  ck "vault-exec.sock is root:synus-vault 0660 and synus is not in that group" "the agent could reach the exec socket" sh -c 'test "$(stat -c "%U:%G %a" /run/synus/vault-exec.sock)" = "root:synus-vault 660" && ! id -nG synus | tr " " "\n" | grep -qx synus-vault'
  ck "synus-vault-exec@ runs as synus, with RuntimeMaxSec=300 and NoNewPrivileges" "exec unit too loose" sh -c 'u=synus-vault-exec@x.service; [ "$(systemctl show -p User --value $u)" = synus ] && [ "$(systemctl show -p RuntimeMaxUSec --value $u)" = 5min ] && [ "$(systemctl show -p NoNewPrivileges --value $u)" = yes ]'
  ck "synus-vault-browser.socket enabled and active (the vault's own browser)" "socket unit not listening" sh -c "systemctl is-enabled synus-vault-browser.socket | grep -qx enabled && systemctl is-active synus-vault-browser.socket | grep -qx active"
  ck "vault-browser.sock is root:synus-vault 0660 and neither synus nor synus-vault-browser is in that group" "the agent or the browser could reach the browser socket" sh -c 'test "$(stat -c "%U:%G %a" /run/synus/vault-browser.sock)" = "root:synus-vault 660" && ! id -nG synus | tr " " "\n" | grep -qx synus-vault && ! id -nG synus-vault-browser | tr " " "\n" | grep -qx synus-vault'
  ck "synus-vault-browser@ runs as synus-vault-browser, RuntimeMaxSec=3min, no capabilities" "browser unit too loose" sh -c 'systemctl show synus-vault-browser@x.service -p User -p RuntimeMaxUSec -p NoNewPrivileges -p CapabilityBoundingSet | tr "\n" " " | grep -q "User=synus-vault-browser" && systemctl show synus-vault-browser@x.service -p RuntimeMaxUSec -p NoNewPrivileges -p CapabilityBoundingSet | tr "\n" " " | grep -q "RuntimeMaxUSec=3min" && [ "$(systemctl show -p NoNewPrivileges --value synus-vault-browser@x.service)" = yes ] && [ -z "$(systemctl show -p CapabilityBoundingSet --value synus-vault-browser@x.service | tr -d " ")" ]'
  ck "synus-vault-browser@ uses the pipe, never a TCP debugging port" "the browser unit exposes --remote-debugging-port" sh -c '! grep -rqs -- "remote-debugging-port" /etc/systemd/system/synus-vault-browser@.service /etc/systemd/system/synus-vault-browser.socket && systemctl cat synus-vault-browser@x.service 2>/dev/null | grep -q "browser-child"'
  ck "synus-link runs as synus-link" "wrong account" runs_as synus-link.service synus-link
  ck "synus-vaultd runs as synus-vault" "wrong account" runs_as synus-vaultd.service synus-vault
  ck "synus-agent runs as synus (not root)" "wrong account" runs_as synus-agent.service synus
  ck "agent API answers on 127.0.0.1:8650/health" "agent unhealthy (journalctl -u synus-agent)" wait_for 60 agent_health
  ck "agent listens on loopback only" "agent reachable from the network" agent_loopback_only
  ck "link is connected to the hub (link-ok == sha256 of the binary)" "link not connected" wait_for 90 link_ok_matches
  ck "no failed synus units" "failed units present" sh -c '! systemctl --failed --no-legend --plain 2>/dev/null | grep -q "^synus"'
  # Regressions: a root helper that hit the default start limit stayed dead until reboot; the outbox env was missing.
  ck "synus-apply.service and synus-broker.service have StartLimitIntervalSec=0" "default start limit still applies (the helper can stay dead after a burst of triggers)" sh -c 'for u in synus-apply.service synus-broker.service; do [ "$(systemctl show -p StartLimitIntervalUSec --value $u)" = 0 ] || { echo "$u: StartLimitIntervalUSec=$(systemctl show -p StartLimitIntervalUSec --value $u)"; exit 1; }; done'
  ck "synus-apply.service Environment contains SYNUS_OUTBOX" "apply unit cannot find the outbox" sh -c 'systemctl show -p Environment --value synus-apply.service | tr " " "\n" | grep -q "^SYNUS_OUTBOX="'
  ck "link journal (since its last start) has no 'cannot give the socket to the agent group' warning" "the link could not chgrp link.sock to synus-spool" sh -c '
    since="$(systemctl show -p ActiveEnterTimestamp --value synus-link.service)"; [ -n "$since" ] || { echo "no ActiveEnterTimestamp"; exit 1; }
    ! journalctl -u synus-link.service --since "$since" --no-pager -o cat 2>/dev/null | grep -qi "cannot give the socket to the agent group"'
  ck "link.sock is group synus-spool and the agent (synus) can open it for writing" "agent cannot reach the link socket" sh -c '
    S=/run/synus-link/link.sock; [ -S "$S" ] || { echo "no socket at $S"; exit 1; }
    [ "$(stat -c %G "$S")" = synus-spool ] || { echo "group is $(stat -c %G "$S")"; exit 1; }
    runuser -u synus -- test -w "$S"'

  local common="NoNewPrivileges=yes PrivateTmp=yes ProtectKernelTunables=yes ProtectKernelModules=yes ProtectControlGroups=yes"
  harden synus-link.service "$common ProtectSystem=strict ProtectHome=yes PrivateDevices=yes ProtectKernelLogs=yes ProtectClock=yes ProtectHostname=yes RestrictNamespaces=yes RestrictRealtime=yes RestrictSUIDSGID=yes LockPersonality=yes MemoryDenyWriteExecute=yes CapabilityBoundingSet= UMask=0077"
  harden synus-vaultd.service "$common ProtectSystem=strict ProtectHome=yes PrivateDevices=yes ProtectKernelLogs=yes ProtectClock=yes ProtectHostname=yes RestrictNamespaces=yes RestrictRealtime=yes RestrictSUIDSGID=yes LockPersonality=yes MemoryDenyWriteExecute=yes CapabilityBoundingSet= UMask=0077"
  harden synus-agent.service "NoNewPrivileges=yes PrivateTmp=yes ProtectSystem=full ProtectKernelTunables=yes ProtectKernelModules=yes ProtectKernelLogs=yes ProtectControlGroups=yes"
  exposure synus-link.service "${VPS_MAX_EXPOSURE_LINK:-4.5}"
  exposure synus-vaultd.service "${VPS_MAX_EXPOSURE_VAULTD:-4.5}"
  exposure synus-agent.service "${VPS_MAX_EXPOSURE_AGENT:-8.5}"
  exposure_info synus-broker.service "root by design; guarded by approvals and a verb allowlist"
  ck "synus (agent) has no sudo and no sudoers drop-in" "synus can sudo" sh -c '! runuser -u synus -- sudo -n true 2>/dev/null && ! test -e /etc/sudoers.d/synus'
  ck "synus-link has no sudo" "synus-link can sudo" sh -c '! runuser -u synus-link -- sudo -n true 2>/dev/null'
  ck "synus is not in the sudo/adm/root groups" "agent account too privileged" sh -c '! id -nG synus | tr " " "\n" | grep -qxE "sudo|adm|root|wheel"'
}

# ---- group: vault (synus-vault user + vault.sock) ------------------------------------------------
g_vault() {
  local S=/run/synus/vault.sock
  ck "synus-vault user exists, no login shell" "account missing or has a shell" user_shell_nologin synus-vault
  ck "synus-vault password locked" "password not locked" pw_locked synus-vault
  ck "synus-vault is not in synus / synus-link / synus-spool" "vault account shares a group with the agent or link" sh -c '! id -nG synus-vault | tr " " "\n" | grep -qxE "synus|synus-link|synus-spool"'
  ck "synus and synus-link are in synus-agent-vault" "cannot reach the socket group" sh -c 'id -nG synus | tr " " "\n" | grep -qx synus-agent-vault && id -nG synus-link | tr " " "\n" | grep -qx synus-agent-vault'
  ck "synus-link is NOT in the synus group" "link can read the agent files" not in_group synus-link synus
  ck "synus-vault state dir is 0700 synus-vault" "wrong perms" stat_is /var/lib/synus-vault "700 synus-vault:synus-vault"
  ck "/run/synus is 0775 root:synus-vault" "wrong perms" stat_is /run/synus "775 root:synus-vault"
  ck "/etc/synus/vaultd.json is 0644 root" "wrong perms" stat_is /etc/synus/vaultd.json "644 root:root"
  ck "/etc/tmpfiles.d/synus-vault.conf recreates /run/synus at boot" "tmpfiles snippet missing" test -s /etc/tmpfiles.d/synus-vault.conf
  ck "vault.sock is a socket" "no socket at $S" test -S "$S"
  ck "vault.sock is 0660 synus-vault:synus-agent-vault" "wrong perms" stat_is "$S" "660 synus-vault:synus-agent-vault"
  ck "synus-vaultd binary answers 'version'" "daemon binary broken" /usr/local/bin/synus-vaultd version
  if command -v python3 >/dev/null 2>&1; then
    local py='import socket,sys;s=socket.socket(socket.AF_UNIX);s.settimeout(5);s.connect("/run/synus/vault.sock")'
    ck "agent (synus) can connect to vault.sock" "agent cannot reach the vault" as synus python3 -c "$py"
    ck "link (synus-link) can connect to vault.sock" "link cannot reach the vault" as synus-link python3 -c "$py"
    ck "an unrelated account (nobody) cannot connect to vault.sock" "socket reachable by everyone" not as nobody python3 -c "$py"
  else
    R_skip "connect to vault.sock as synus / synus-link / nobody" "python3 not installed on the host"
  fi
  ck "agent cannot read the vault state dir" "vault keys exposed to the agent" not as synus ls /var/lib/synus-vault
  ck "link cannot read the vault state dir" "vault keys exposed to the link" not as synus-link ls /var/lib/synus-vault
  ck "vault cannot read the link state" "vault reaches link secrets" not as synus-vault ls /var/lib/synus-link
  ck "vault cannot read the agent home" "vault reaches agent files" not as synus-vault ls /home/synus/.synus
  # The vault's own browser (PVAULT-NODE 3.8): logins are typed here, never into the agent's browser.
  ck "synus-vault-browser user exists, no login shell" "account missing or has a shell" user_shell_nologin synus-vault-browser
  ck "synus-vault-browser password locked" "password not locked" pw_locked synus-vault-browser
  ck "synus-vault-browser is not in synus / synus-link / synus-spool / synus-agent-vault / synus-vault" "browser account shares a group with the agent, the link or the vault" sh -c '! id -nG synus-vault-browser | tr " " "\n" | grep -qxE "synus|synus-link|synus-spool|synus-agent-vault|synus-vault"'
  ck "synus-vault-browser profile dir is 0700 synus-vault-browser" "wrong perms" stat_is /var/lib/synus-vault-browser "700 synus-vault-browser:synus-vault-browser"
  ck "agent cannot read the vault browser profile dir" "logged-in cookies of the vault browser exposed to the agent" not as synus ls /var/lib/synus-vault-browser
  ck "vault (synus-vault) cannot read the vault browser profile dir" "browser profile reachable from the vault account" not as synus-vault ls /var/lib/synus-vault-browser
  ck "vault browser cannot read the vault state, the link state or the agent home" "browser account reaches secrets" sh -c '! runuser -u synus-vault-browser -- ls /var/lib/synus-vault >/dev/null 2>&1 && ! runuser -u synus-vault-browser -- ls /var/lib/synus-link >/dev/null 2>&1 && ! runuser -u synus-vault-browser -- ls /home/synus/.synus >/dev/null 2>&1'
  ck "the browser binary is root-owned and not writable by the agent or the browser" "agent could replace the code the vault browser runs" sh -c '
    b="$(systemctl cat synus-vault-browser@x.service 2>/dev/null | sed -n "s/^Environment=SYNUS_VAULT_BROWSER_BIN=//p" | head -n1)"
    [ -n "$b" ] || { echo "no SYNUS_VAULT_BROWSER_BIN in the unit (no Chromium found at install time?)"; exit 1; }
    test "$(stat -c %U "$b")" = root && ! runuser -u synus -- test -w "$b" && ! runuser -u synus-vault-browser -- test -w "$b" && ! runuser -u synus -- test -w "$(dirname "$b")"'
ck "no process of synus-vault-browser listens on a TCP port (pipe only)" "the vault browser exposes a TCP port" sh -c 'pids=$(pgrep -d "|" -u synus-vault-browser); [ -z "$pids" ] || ! ss -H -ltnp 2>/dev/null | grep -Eq "pid=($pids)[,)]"'
  # Regression: the sandboxed unit once started fine but Chromium died inside it. Launch it under the unit's own [Service] properties.
  local cb=/opt/synus-vault-browser/chromium/chrome-headless-shell
  if [ -x "$cb" ]; then
    ck "chrome-headless-shell runs under the synus-vault-browser@ sandbox (--dump-dom of a data: URL)" "the browser cannot start inside its own unit" vault_browser_smoke "$cb"
  else
    R_skip "chrome-headless-shell runs under the synus-vault-browser@ sandbox" "$cb not installed"
  fi
}
# vault_browser_smoke BIN : transient unit with the template's [Service] properties (minus stdio, ExecStart*, Type).
vault_browser_smoke() {
  local bin="$1" line k out marker=vps-browser-ok in_svc=0 args=()
  while IFS= read -r line; do
    case "$line" in
      "["*) [ "$line" = "[Service]" ] && in_svc=1 || in_svc=0; continue ;;
      ''|'#'*|';'*) continue ;;
    esac
    [ "$in_svc" = 1 ] || continue
    k="${line%%=*}"
    case "$k" in StandardInput|StandardOutput|StandardError|ExecStart*|Type) continue ;; esac
    case "$line" in *=*) ;; *) continue ;; esac
    args+=(-p "${line//%i/vps-check}")
  done < <(systemctl cat synus-vault-browser@.service 2>/dev/null)
  [ "${#args[@]}" -gt 0 ] || { echo "no [Service] properties found in synus-vault-browser@.service"; return 1; }
  out="$(timeout 90 systemd-run --wait --pipe --collect -q "${args[@]}" "$bin" --headless --disable-gpu \
        --user-data-dir=/tmp/vps-check-profile --dump-dom "data:text/html,<p>$marker</p>" 2>&1)" || { echo "systemd-run failed: $(printf '%s' "$out" | tail -n 3)"; return 1; }
  printf '%s' "$out" | grep -qF "$marker" || { echo "marker missing in output: $(printf '%s' "$out" | head -c 200)"; return 1; }
}

# ---- group: dirs (spool, inbox, outbox, state, broker queue) -------------------------------------
g_dirs() {
  local d I=/var/lib/synus-inbox O=/var/lib/synus-outbox f
  ck "/var/lib/synus-link is 0700 synus-link" "wrong perms" stat_is /var/lib/synus-link "700 synus-link:synus-link"
  ck "link ctl dir is 0700" "wrong perms" stat_is /var/lib/synus-link/ctl "700 synus-link:synus-link"
  ck "link tmp dir is 0700" "wrong perms" stat_is /var/lib/synus-link/tmp "700 synus-link:synus-link"
  ck "/var/spool/synus is 2770 synus-link:synus-spool" "wrong perms" stat_is /var/spool/synus "2770 synus-link:synus-spool"
  for d in jobs processing results blobs tmp; do ck "spool/$d is 2770 (group inherited)" "wrong perms" stat_is "/var/spool/synus/$d" "2770 synus-link:synus-spool"; done
  ck "/var/lib/synus-cron-decisions is 0755 synus-link" "wrong perms" stat_is /var/lib/synus-cron-decisions "755 synus-link:synus-link"
  ck "inbox $I is 2750 synus-link:synus (link writes, agent reads)" "wrong perms" stat_is "$I" "2750 synus-link:synus"
  ck "outbox $O is 2770 synus:synus-link (agent writes, link reads)" "wrong perms" stat_is "$O" "2770 synus:synus-link"
  ck "/etc/synus is 0755 root" "wrong perms" stat_is /etc/synus "755 root:root"
  ck "agent home /home/synus/.synus is 0700 synus" "wrong perms" stat_is /home/synus/.synus "700 synus:synus"
  ck "broker queue /var/spool/synus-broker is 0750 root:synus-link" "wrong perms" stat_is /var/spool/synus-broker "750 root:synus-link"
  ck "broker requests dir is 0730 root:synus-link" "wrong perms" stat_is /var/spool/synus-broker/requests "730 root:synus-link"
  ck "broker approvals dir is 0730 root:synus-link" "wrong perms" stat_is /var/spool/synus-broker/approvals "730 root:synus-link"
  ck "broker responses dir is 0750 root:synus-link" "wrong perms" stat_is /var/spool/synus-broker/responses "750 root:synus-link"
  ck "broker state /var/lib/synus-broker is 0700 root" "wrong perms" stat_is /var/lib/synus-broker "700 root:root"
  # Behaviour, not just modes.
  f="$I/.vps-check-$$"
  ck "link can write into the inbox and the agent can read it" "inbox hand-off broken" sh -c "
    runuser -u synus-link -- sh -c 'umask 027; echo hello > \"\$1\"' _ '$f' && [ \"\$(runuser -u synus -- cat '$f')\" = hello ]"
  ck "inbox file inherits group synus (setgid)" "setgid not inherited" sh -c "[ \"\$(stat -c %G '$f')\" = synus ]"
  ck "agent cannot write into the inbox" "agent can forge inbox files" not as synus sh -c "echo x > '$I/.vps-forged-$$'"
  rm -f "$f" "$I/.vps-forged-$$"
  f="$O/.vps-check-$$"
  ck "agent can write into the outbox and the link can read it" "outbox hand-off broken" sh -c "
    runuser -u synus -- sh -c 'umask 0007; echo hello > \"\$1\"' _ '$f' && [ \"\$(runuser -u synus-link -- cat '$f')\" = hello ]"
  ck "outbox file inherits group synus-link (setgid)" "setgid not inherited" sh -c "[ \"\$(stat -c %G '$f')\" = synus-link ]"
  ck "an unrelated account (nobody) cannot read the outbox" "outbox world-readable" not as nobody cat "$f"
  rm -f "$f"
  # Regression: the link made task dirs the agent could not enter (EPERM on attachments).
  local t="$I/.vps-task-$$"
  ck "inbox hand-off: task dir (0755) + file (0644) made by the link are readable by the agent" "agent cannot read an attachment the way the link creates it" sh -c "
    runuser -u synus-link -- sh -c 'umask 077; mkdir \"\$1\" && chmod 0755 \"\$1\" && echo hello > \"\$1/a.txt\" && chmod 0644 \"\$1/a.txt\"' _ '$t' &&
    [ \"\$(runuser -u synus -- cat '$t/a.txt')\" = hello ] && runuser -u synus -- ls '$t' >/dev/null"
  rm -rf "$t"
  # Regression: files must be readable by the link once the agent put them in an outbox task dir (a plain create; the
  # mv-from-home case depends on the file's own mode and is not driven here).
  t="$O/.vps-task-$$"
  ck "outbox hand-off: file the agent created in a task dir is readable by the link" "link cannot read the agent's outbox files" sh -c "
    runuser -u synus -- sh -c 'umask 0007; mkdir \"\$1\" && echo hello > \"\$1/a.txt\"' _ '$t' &&
    [ \"\$(runuser -u synus-link -- cat '$t/a.txt')\" = hello ] && runuser -u synus-link -- ls '$t' >/dev/null"
  rm -rf "$t"
  ck "agent cannot list the link state" "link secrets visible to the agent" not as synus ls /var/lib/synus-link
  ck "agent cannot list the broker queue or broker state" "broker dirs visible to the agent" sh -c '! runuser -u synus -- ls /var/spool/synus-broker/requests 2>/dev/null && ! runuser -u synus -- ls /var/lib/synus-broker 2>/dev/null'
  ck "an unrelated account (nobody) cannot write the spool" "spool open to everyone" not as nobody touch /var/spool/synus/jobs/.vps-nobody
  rm -f /var/spool/synus/jobs/.vps-nobody
}

# ---- group: update + rollback (synus-link self-swap, plus the agent restart trigger) -------------
swap_to() { # swap_to FILE TIMEOUT TAG -> sets SWAP_STATUS (ok | rolled_back | timeout)
  local src="$1" t="$2" tag="$3" sha i=0 f=/var/lib/synus-link/ctl/swap-link-result since j
  sha="$(sha256sum "$src" | cut -d' ' -f1)"
  since="$(date +%s)"
  as synus-link rm -f "$f"
  install -m 0600 -o synus-link -g synus-link "$src" /var/lib/synus-link/tmp/synus-link.new
  printf '{"version":"vps-check-%s","sha256":"%s"}\n' "$tag" "$sha" | as synus-link tee /var/lib/synus-link/ctl/swap-link-request >/dev/null
  SWAP_STATUS=timeout
  while [ "$i" -lt "$t" ]; do
    if [ -s "$f" ]; then SWAP_STATUS="$(sed -n 's/.*"status": *"\([^"]*\)".*/\1/p' "$f" | head -n1)"; return 0; fi
    # The restarted link consumes the result file (update.ReconcileSwap) and can win the race: read its log line too.
    j="$(journalctl -u synus-link --since "@$since" -o cat --no-pager 2>/dev/null)"
    if printf '%s' "$j" | grep -q "msg=\"synus-link updated\" version=vps-check-$tag\$"; then SWAP_STATUS=ok; return 0; fi
    if printf '%s' "$j" | grep -q "rolled back\" version=vps-check-$tag\$"; then SWAP_STATUS=rolled_back; return 0; fi
    sleep 2; i=$((i + 2))
  done
  return 0
}
g_update() {
  local T="${VPS_SWAP_TIMEOUT:-150}" orig good bad w=/var/tmp/vps-check-swap pid0 i
  mkdir -p "$w"; chmod 700 "$w"
  # 1. agent restart through the root .path unit
  pid0="$(sd_prop synus-agent.service MainPID)"
  as synus-link sh -c 'date +%s > /var/lib/synus-link/ctl/restart-agent'
  i=0; while [ "$i" -lt 90 ]; do
    [ "$(sd_prop synus-agent.service MainPID)" != "$pid0" ] && [ "$(sd_prop synus-agent.service MainPID)" != 0 ] && break
    sleep 2; i=$((i + 2))
  done
  ck "restart-agent trigger file restarts the agent (new PID)" "agent PID unchanged ($pid0): synus-agent-restart.path did not fire" \
    sh -c "[ \"$(sd_prop synus-agent.service MainPID)\" != '$pid0' ]"
  ck "agent healthy again after the trigger restart" "agent did not come back" wait_for 150 agent_health

  # 2. link binary swap (update) and rollback
  if ! link_ok_matches >/dev/null 2>&1; then
    R_fail "link self-update + rollback" "the link is not connected to the hub, so the swap cannot be verified (needs a reachable hub)"
    rm -rf "$w"; return
  fi
  orig="$w/orig"; good="$w/good"; bad="$w/bad"
  cp /usr/local/bin/synus-link "$orig"
  cp "$orig" "$good"; printf '\0' >> "$good"                 # same program, different sha256: a valid "new version"
  printf '#!/bin/sh\nexit 1\n' > "$bad"; chmod 755 "$orig" "$good" "$bad"   # a "new version" that never connects
  local osha gsha; osha="$(sha256sum "$orig" | cut -d' ' -f1)"; gsha="$(sha256sum "$good" | cut -d' ' -f1)"

  swap_to "$good" "$T" good
  [ "$SWAP_STATUS" = ok ] && R_pass "update: swap to a new link binary reports ok" || R_fail "update: swap to a new link binary reports ok" "status=$SWAP_STATUS (journalctl -u synus-link-swap)"
  ck "update: /usr/local/bin/synus-link is now the new binary" "binary not replaced" sh -c "[ \"\$(sha256sum /usr/local/bin/synus-link | cut -d' ' -f1)\" = '$gsha' ]"
  ck "update: previous binary kept as synus-link.prev" "no rollback copy" sh -c "[ \"\$(sha256sum /usr/local/bin/synus-link.prev | cut -d' ' -f1)\" = '$osha' ]"
  ck "update: link active and reconnected on the new binary" "link not connected after the update" wait_for 90 link_ok_matches
  ck "update: synus-vaultd restarted on the new binary and has its socket" "vault down after the update" sh -c "systemctl is-active synus-vaultd >/dev/null && test -S /run/synus/vault.sock"

  swap_to "$bad" "$T" bad
  [ "$SWAP_STATUS" = rolled_back ] && R_pass "rollback: a binary that never reconnects is rolled back" || R_fail "rollback: a binary that never reconnects is rolled back" "status=$SWAP_STATUS (wanted rolled_back)"
  ck "rollback: previous (good) binary restored byte for byte" "wrong binary after rollback" sh -c "[ \"\$(sha256sum /usr/local/bin/synus-link | cut -d' ' -f1)\" = '$gsha' ]"
  ck "rollback: link active and connected again" "link down after the rollback" wait_for 120 link_ok_matches
  ck "rollback: vault socket is back" "vault down after the rollback" wait_for 30 test -S /run/synus/vault.sock

  swap_to "$orig" "$T" restore
  [ "$SWAP_STATUS" = ok ] && R_pass "restore: swapped back to the original binary" || R_fail "restore: swapped back to the original binary" "status=$SWAP_STATUS"
  ck "restore: link connected on the original binary" "link not connected" wait_for 90 link_ok_matches
  ck "swap leaves no temp dirs behind" "leftover synus-link.swap.* dirs" sh -c '! ls -d /usr/local/bin/synus-link.swap.* 2>/dev/null | grep -q .'
  rm -rf "$w"
  R_skip "agent (venv) update + rollback" "needs the hub to announce a version: run tests/vps/driver.py phase1 (step 6) for that"
}

# ---- group: reboot (two halves; the client reboots the target in between) ------------------------
boot_token() { # kernel boot id + start time of PID 1: changes on a real reboot AND on `wsl --terminate`
  printf '%s:%s' "$(cat /proc/sys/kernel/random/boot_id)" "$(awk '{print $22}' /proc/1/stat)"
}
init_start_epoch() { echo $(( $(awk '/^btime/{print $2}' /proc/stat) + $(awk '{print $22}' /proc/1/stat) / $(getconf CLK_TCK) )); }
all_core_active() { [ "$(systemctl is-active synus-link.service synus-vaultd.service synus-agent.service | sort -u)" = active ]; }
g_reboot_pre() {
  boot_token > /var/tmp/vps-check-bootid
  fingerprint > /var/tmp/vps-check-fp
  # A PASS (not only INFO): run_group counts a group with no PASS/FAIL/SKIP line as a transport failure.
  if [ -s /var/tmp/vps-check-bootid ] && [ -s /var/tmp/vps-check-fp ]; then R_pass "recorded boot id and node fingerprint before the reboot"
  else R_fail "recorded boot id and node fingerprint before the reboot" "could not write /var/tmp/vps-check-*"; fi
}
mono() { sd_prop "$1" ActiveEnterTimestampMonotonic; }
g_reboot_post() {
  local old new fp0 fp1 boot_epoch f=/var/lib/synus-link/ctl/link-ok
  old="$(cat /var/tmp/vps-check-bootid 2>/dev/null)"; new="$(boot_token)"
  [ -n "$old" ] && [ "$old" != "$new" ] && R_pass "host really rebooted (boot id changed)" || R_fail "host really rebooted (boot id changed)" "boot token unchanged"
  wait_for 180 all_core_active
  local u; for u in synus-link.service synus-vaultd.service synus-agent.service; do
    ck "after reboot: $u active" "did not come back (journalctl -b -u ${u%.service})" unit_active "$u"
  done
  ck "after reboot: broker/apply/restart/stop/uninstall/swap path units active" "path units not watching" sh -c '
    for p in synus-broker.path synus-apply.path synus-agent-restart.path synus-agent-stop.path synus-host-uninstall.path synus-link-swap.path; do
      [ "$(systemctl is-active $p)" = active ] || { echo "$p: $(systemctl is-active $p)"; exit 1; }; done'
  ck "after reboot: /run/synus recreated with vault.sock (660 synus-vault:synus-agent-vault)" "vault socket missing or wrong perms" \
    sh -c 'for i in $(seq 1 30); do [ -S /run/synus/vault.sock ] && break; sleep 1; done; [ "$(stat -c "%a %U:%G" /run/synus/vault.sock)" = "660 synus-vault:synus-agent-vault" ]'
  ck "after reboot: agent answers /health" "agent not healthy" wait_for 150 agent_health
  boot_epoch="$(init_start_epoch)"
  ck "after reboot: link reconnected to the hub (fresh link-ok)" "link-ok not rewritten after boot (hub unreachable?)" \
    wait_for 180 sh -c "[ -s $f ] && [ \"\$(stat -c %Y $f)\" -ge $boot_epoch ]"
  fp0="$(cat /var/tmp/vps-check-fp 2>/dev/null)"; fp1="$(fingerprint)"
  [ -n "$fp1" ] && [ "$fp0" = "$fp1" ] && R_pass "after reboot: node key fingerprint unchanged" || R_fail "after reboot: node key fingerprint unchanged" "before '$fp0' after '$fp1'"
  # The vault must be up before the link and the agent look for its socket.
  local mv ml ma; mv="$(mono synus-vaultd.service)"; ml="$(mono synus-link.service)"; ma="$(mono synus-agent.service)"
  if [ -n "$mv" ] && [ "$mv" != 0 ] && [ -n "$ml" ] && [ -n "$ma" ]; then
    if [ "$mv" -le "$ml" ] && [ "$mv" -le "$ma" ]; then R_pass "boot order: synus-vaultd started before synus-link and synus-agent"
    else R_fail "boot order: synus-vaultd started before synus-link and synus-agent" \
      "vaultd=$mv link=$ml agent=$ma (us). The units have no After=synus-vaultd.service, so they can find no socket at boot"; fi
  else R_skip "boot order" "no monotonic timestamps"; fi
  ck "after reboot: no failed synus units" "failed units present" sh -c '! systemctl --failed --no-legend --plain 2>/dev/null | grep -q "^synus"'
  ck "after reboot: swapfile (if any) active or none configured" "fstab has the swapfile but it is not active" sh -c '! grep -q "^/swapfile.synus " /etc/fstab || swapon --show=NAME --noheadings | grep -qx /swapfile.synus'
  rm -f /var/tmp/vps-check-bootid /var/tmp/vps-check-fp
}

# ---- group: repair / upgrade of an older install -------------------------------------------------
reinstall() { # reinstall SCRIPT_OR_EMPTY -> rc ; uses hub from state.json, no token (already registered)
  local src="$1" hub out=/var/tmp/vps-reinstall.out rc proto='=https' args="${VPS_INSTALL_ARGS:-}"
  hub="${VPS_HUB:-$(hub_from_state)}"
  case "$args" in *--insecure-dev*) proto='=https,http' ;; esac
  [ -n "$hub" ] || { echo "no hub url (state.json has none and --hub not given)"; return 97; }
  if [ -n "$src" ]; then
    # shellcheck disable=SC2086
    bash "$src" --hub "$hub" $args >"$out" 2>&1; rc=$?
  else
    # shellcheck disable=SC2086
    curl -fsSL --proto "$proto" "$hub/install.sh" | bash -s -- --hub "$hub" $args >"$out" 2>&1; rc=${PIPESTATUS[1]}
  fi
  [ "$rc" = 0 ] || { echo "installer exit $rc: $(grep -h SYNUS_ERROR "$out" | tail -n1 | head -c 300) | $(tail -n2 "$out" | tr '\n' ' ' | head -c 300)"; }
  rm -f "$out"; return "$rc"
}
g_repair() {
  local fp0 fp1 tok0 tok1 cur=""
  [ -s /var/lib/synus-link/state.json ] || { R_fail "repair" "no existing install to repair"; return; }
  [ -f /root/.synus-vps-installer.sh ] && cur=/root/.synus-vps-installer.sh
  fp0="$(fingerprint)"; tok0="$(node_token_hash)"
  if [ -f /root/.synus-vps-old-installer.sh ]; then
    ck "older installer runs over the current install" "old installer failed" reinstall /root/.synus-vps-old-installer.sh
  else
    # No real old version supplied: strip the install down to what an older (pre-vault, pre-hardening) one left.
    R_info "no --old-installer: simulating an older install (no vault, weakened link unit, wrong perms, no broker, no helper CLI)"
    systemctl disable --now synus-vault-exec.socket synus-vault-browser.socket synus-vaultd.service >/dev/null 2>&1
    rm -rf /var/lib/synus-vault-browser /opt/synus-vault-browser
    rm -f /etc/systemd/system/synus-vault-browser.socket /etc/systemd/system/synus-vault-browser@.service
    rm -f /etc/systemd/system/synus-vault-exec.socket /etc/systemd/system/synus-vault-exec@.service /etc/systemd/system/synus-vaultd.service /etc/synus/vaultd.json /etc/tmpfiles.d/synus-vault.conf /usr/local/bin/synus
    rm -rf /run/synus
    id -u synus-vault-browser >/dev/null 2>&1 && userdel synus-vault-browser >/dev/null 2>&1
    id -u synus-vault >/dev/null 2>&1 && userdel synus-vault >/dev/null 2>&1
    getent group synus-agent-vault >/dev/null && groupdel synus-agent-vault >/dev/null 2>&1
    sed -i '/^NoNewPrivileges=/d;/^ProtectSystem=/d;/^MemoryDenyWriteExecute=/d;/^SystemCallFilter=/d' /etc/systemd/system/synus-link.service
    systemctl disable --now synus-broker.path >/dev/null 2>&1
    rm -f /etc/systemd/system/synus-broker.path /etc/systemd/system/synus-broker.service /usr/local/sbin/synus-broker
    chmod 0777 /var/lib/synus-inbox 2>/dev/null; rm -rf /var/lib/synus-outbox
    systemctl daemon-reload
    systemctl restart synus-link.service >/dev/null 2>&1
    ck "simulated older install is really broken (vault group, broker, outbox gone)" "simulation did not take" \
      sh -c '! getent group synus-agent-vault >/dev/null && [ ! -e /usr/local/sbin/synus-broker ] && [ ! -d /var/lib/synus-outbox ]'
  fi
  PFX="repair: " ; ck "installer re-run on the old install exits 0 (no join token needed)" "re-run failed" reinstall "$cur"; PFX=""
  PFX="after repair: "
  ck "registration kept: node key fingerprint unchanged" "fingerprint changed ($fp0 -> $(fingerprint))" sh -c "[ -n '$fp0' ] && [ \"\$(runuser -u synus-link -- env HOME=/var/lib/synus-link SYNUS_LINK_STATE=/var/lib/synus-link /usr/local/bin/synus-link pubkey --fingerprint | tr -d '\r' | tail -n1)\" = '$fp0' ]"
  tok1="$(node_token_hash)"
  [ -n "$tok0" ] && [ "$tok0" = "$tok1" ] && R_pass "after repair: node token kept (no re-registration)" || R_fail "after repair: node token kept (no re-registration)" "token hash $tok0 -> $tok1"
  g_units; g_vault; g_dirs
  ck "synus CLI restored" "helper CLI missing" test -x /usr/local/bin/synus
  ck "broker restored and enabled" "broker missing" sh -c 'test -x /usr/local/sbin/synus-broker && systemctl is-enabled synus-broker.path | grep -qx enabled'
  PFX=""
  # Idempotence: a second run changes nothing that matters.
  PFX="idempotent re-run: "
  ck "second run exits 0" "re-run failed" reinstall "$cur"
  fp1="$(fingerprint)"; [ "$fp0" = "$fp1" ] && R_pass "fingerprint unchanged" || R_fail "fingerprint unchanged" "$fp0 -> $fp1"
  ck "link connected again" "link not connected" wait_for 120 link_ok_matches
  PFX=""
}

# ---- group: uninstall leaves nothing --------------------------------------------------------------
g_uninstall() {
  local u rc out
  [ -x /usr/local/sbin/synus-uninstall ] || { R_fail "uninstall" "/usr/local/sbin/synus-uninstall is missing"; return; }
  out="$(/usr/local/sbin/synus-uninstall --yes --purge 2>&1)"; rc=$?
  [ "$rc" = 0 ] && R_pass "synus-uninstall --yes --purge exits 0" || R_fail "synus-uninstall --yes --purge exits 0" "exit $rc: $(printf '%s' "$out" | tail -n3 | tr '\n' ' ' | head -c 300)"
  ck "no synus unit files left" "unit files remain" sh -c '! ls /etc/systemd/system/synus-* /etc/systemd/system/*/synus-* 2>/dev/null | grep -q .'
  ck "no synus unit known to systemd" "units still listed" sh -c '! systemctl list-unit-files "synus-*" --no-legend --no-pager | grep -q .'
  ck "no synus unit active or failed" "units still loaded" sh -c '! systemctl list-units "synus-*" --all --no-legend --no-pager | grep -q .'
  ck "no synus binaries (/usr/local/bin, /usr/local/sbin)" "binaries remain" sh -c '! ls /usr/local/bin/synus* /usr/local/sbin/synus* 2>/dev/null | grep -q .'
  local p
  for p in /etc/synus /var/lib/synus-link /var/lib/synus-vault /var/lib/synus-vault-browser /opt/synus-vault-browser /var/lib/synus-inbox /var/lib/synus-outbox \
           /var/lib/synus-cron-decisions /var/lib/synus-broker /var/spool/synus /var/spool/synus-broker /run/synus \
           /etc/tmpfiles.d/synus-vault.conf /home/synus /var/log/synus-install.log /swapfile.synus /etc/sudoers.d/synus \
           /etc/apt/sources.list.d/synus-universe.list /run/systemd/transient/removal-of-synus.service; do
    ck "removed: $p" "still exists" test ! -e "$p"
  done
  ck "removed: /usr/local/bin/synus-link.swap.* and .prev/.new leftovers" "leftovers" sh -c '! ls /usr/local/bin/synus-link.* 2>/dev/null | grep -q .'
  for u in synus synus-link synus-vault synus-vault-browser; do ck "user removed: $u" "account still exists" not id -u "$u"; done
  for u in synus synus-link synus-vault synus-spool synus-agent-vault; do ck "group removed: $u" "group still exists" not getent group "$u"; done
  ck "no process left running as the synus accounts" "stray processes" sh -c '! pgrep -u synus,synus-link,synus-vault,synus-vault-browser 2>/dev/null | grep -q .'
  ck "nothing listens on :8650 any more" "port still open" sh -c '! ss -H -ltn "sport = :8650" | grep -q .'
  ck "swap entry removed from /etc/fstab" "fstab still has the swapfile" sh -c '! grep -q "synus-swap\|/swapfile.synus" /etc/fstab'
  ck "no Synus lingering session left" "linger file remains" sh -c '! test -e /var/lib/systemd/linger/synus'
}

# ---- remote dispatcher ----------------------------------------------------------------------------
remote_main() {
  exec </dev/null
  export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
  GRP="$1"
  [ "$(id -u)" = 0 ] || { R_fail "remote shell is root" "uid $(id -u): the ssh user needs passwordless sudo"; return; }
  case "$GRP" in
    conn)        R_info "connected as root on $(hostname) ($(uname -sr))"; command -v systemctl >/dev/null 2>&1 && R_pass "systemctl present" || R_fail "systemctl present" "not a systemd host" ;;
    install)     g_install ;;
    units)       g_units ;;
    vault)       g_vault ;;
    dirs)        g_dirs ;;
    update)      g_update ;;
    reboot_pre)  g_reboot_pre ;;
    reboot_post) g_reboot_post ;;
    repair)      g_repair ;;
    uninstall)   g_uninstall ;;
    *)           R_fail "remote group" "unknown group $GRP" ;;
  esac
}

# ================================================================================================
# CLIENT HALF: runs on your machine.
# ================================================================================================
SELF="${BASH_SOURCE[0]:-$0}"
HERE="$(cd "$(dirname "$SELF")" && pwd)"
MODE="" HOST="" SSH_USER="root" KEY="" PORT=22 DISTRO="Ubuntu-24.04"
HUB="" INSTALLER="" OLD_INSTALLER="" INSTALL_ARGS=""
ONLY="" SKIP="" YES=0 NO_UNINSTALL=0 NO_REBOOT=0
PASSES=0 FAILS=0 SKIPS=0
ALL_GROUPS="install units vault dirs update reboot repair uninstall"
LOG=""

cusage() { sed -n '2,/^# -----/p' "$SELF" | sed 's/^# \{0,1\}//' | head -n 45; }
say() { printf '%s\n' "$*" | tee -a "$LOG" >/dev/null; printf '%s\n' "$*"; }
die() { printf 'check-vps: %s\n' "$*" >&2; exit 255; }

# tx_stdin GROUP  : run the remote half with this script on stdin (env vars prepended)
# tx_root 'cmd'   : run one simple command as root on the target (stdin free); no single quotes in cmd
SSH_OPTS=()
sudo_pfx() { if [ "$SSH_USER" = root ]; then printf ''; else printf 'sudo -n '; fi; }
tx_stdin() {
  local g="$1"
  case "$MODE" in
    ssh)   "${SSH_CMD[@]}" "$(sudo_pfx)bash -s -- __remote $g" ;;
    wsl)   MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*' wsl.exe -d "$DISTRO" -u root -- bash -s -- __remote "$g" | tr -d '\r' ;;
    local) if [ "$(id -u)" = 0 ]; then bash -s -- __remote "$g"; else sudo -n bash -s -- __remote "$g"; fi ;;
  esac
}
tx_root() {
  case "$MODE" in
    ssh)   "${SSH_CMD[@]}" "$(sudo_pfx)bash -c '$1'" ;;
    wsl)   MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*' wsl.exe -d "$DISTRO" -u root -- bash -c "$1" | tr -d '\r' ;;
    local) if [ "$(id -u)" = 0 ]; then bash -c "$1"; else sudo -n bash -c "$1"; fi ;;
  esac
}
tx_put() { # tx_put LOCALFILE REMOTEPATH (0600 root)
  case "$MODE" in
    ssh)   "${SSH_CMD[@]}" "$(sudo_pfx)bash -c 'umask 077; cat > $2'" < "$1" ;;
    wsl)   MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*' wsl.exe -d "$DISTRO" -u root -- bash -c "umask 077; cat > $2" < "$1" ;;
    local) if [ "$(id -u)" = 0 ]; then bash -c "umask 077; cat > $2" < "$1"; else sudo -n bash -c "umask 077; cat > $2" < "$1"; fi ;;
  esac
}

emit_env() {
  local v
  for v in VPS_HUB VPS_INSTALL_ARGS VPS_MAX_EXPOSURE_LINK VPS_MAX_EXPOSURE_VAULTD VPS_MAX_EXPOSURE_AGENT VPS_SWAP_TIMEOUT; do
    [ -n "${!v:-}" ] && printf 'export %s=%q\n' "$v" "${!v}"
  done
  # The join token travels on stdin (inside the ssh channel), never on a command line.
  [ "${1:-}" = install ] && [ -n "${SYNUS_JOIN_TOKEN:-}" ] && printf 'export SYNUS_JOIN_TOKEN=%q\n' "$SYNUS_JOIN_TOKEN"
  return 0
}

# Run one remote group and fold its machine lines into PASS/FAIL/SKIP output.
run_group() {
  local g="$1" label="${2:-$1}" line kind a b got=0 rc tmp
  say ""; say "=== $label ==="
  tmp="$(mktemp)"
  { emit_env "$g"; cat "$SELF"; } | tx_stdin "$g" > "$tmp" 2>&1; rc=$?
  while IFS= read -r line; do
    case "$line" in
      @@PASS*)  IFS=$'\t' read -r kind a <<<"$line"; PASSES=$((PASSES + 1)); got=1; say "PASS  [$label] $a" ;;
      @@FAIL*)  IFS=$'\t' read -r kind a b <<<"$line"; FAILS=$((FAILS + 1)); got=1; say "FAIL  [$label] $a -- ${b:-no detail}" ;;
      @@SKIP*)  IFS=$'\t' read -r kind a b <<<"$line"; SKIPS=$((SKIPS + 1)); got=1; say "SKIP  [$label] $a -- ${b:-}" ;;
      @@INFO*)  IFS=$'\t' read -r kind a <<<"$line"; say "info  [$label] $a" ;;
      '')       ;;
      *)        printf '%s\n' "      | $line" >> "$LOG" ;;
    esac
  done < "$tmp"
  if [ "$got" = 0 ]; then
    FAILS=$((FAILS + 1))
    say "FAIL  [$label] group did not run -- transport/remote error (exit $rc): $(tail -n 3 "$tmp" | tr '\n' ' ' | head -c 300)"
  fi
  rm -f "$tmp"
}

want() { # want GROUP -> is it selected?
  local g="$1"
  if [ -n "$ONLY" ]; then case ",$ONLY," in *",$g,"*) ;; *) return 1 ;; esac; fi
  case ",$SKIP," in *",$g,"*) return 1 ;; esac
  return 0
}
skip_group() { SKIPS=$((SKIPS + 1)); say ""; say "=== $1 ==="; say "SKIP  [$1] whole group -- $2"; }

boot_id() { tx_root 'echo $(cat /proc/sys/kernel/random/boot_id):$(awk "{print \$22}" /proc/1/stat)' 2>/dev/null | tr -d '\r\n '; }

do_reboot_group() {
  local old new waited=0 max="${VPS_REBOOT_TIMEOUT:-480}"
  if [ "$MODE" = local ]; then skip_group reboot "refusing to reboot the machine this script runs on (--local)"; return; fi
  if [ "$NO_REBOOT" = 1 ]; then skip_group reboot "--no-reboot"; return; fi
  run_group reboot_pre "reboot"
  old="$(boot_id)"
  say "info  [reboot] rebooting the target (waiting up to ${max}s for it to come back)"
  case "$MODE" in
    wsl) wsl.exe --terminate "$DISTRO" >/dev/null 2>&1 ;;
    ssh) tx_root 'systemctl reboot' >/dev/null 2>&1 ;;
  esac
  sleep 15
  while [ "$waited" -lt "$max" ]; do
    new="$(boot_id)"
    [ -n "$new" ] && [ "$new" != "$old" ] && break
    sleep 10; waited=$((waited + 10))
  done
  if [ -z "${new:-}" ] || [ "$new" = "$old" ]; then
    FAILS=$((FAILS + 1)); say "FAIL  [reboot] host did not come back within ${max}s -- no new boot id answered"; return
  fi
  say "info  [reboot] host is back after about $((waited + 15))s"
  run_group reboot_post "reboot"
}

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --host)          HOST="${2:?--host needs a value}"; MODE=ssh; shift 2 ;;
      --user)          SSH_USER="${2:?}"; shift 2 ;;
      --key)           KEY="${2:?}"; shift 2 ;;
      --port)          PORT="${2:?}"; shift 2 ;;
      --wsl)           MODE=wsl; if [ $# -ge 2 ] && [ "${2#-}" = "$2" ]; then DISTRO="$2"; shift; fi; shift ;;
      --local)         MODE=local; shift ;;
      --hub)           HUB="${2:?}"; shift 2 ;;
      --installer)     INSTALLER="${2:?}"; shift 2 ;;
      --old-installer) OLD_INSTALLER="${2:?}"; shift 2 ;;
      --install-args)  INSTALL_ARGS="${2:?}"; shift 2 ;;
      --only)          ONLY="${2:?}"; shift 2 ;;
      --skip)          SKIP="${2:?}"; shift 2 ;;
      --no-uninstall)  NO_UNINSTALL=1; shift ;;
      --no-reboot)     NO_REBOOT=1; shift ;;
      --yes)           YES=1; shift ;;
      -h|--help)       cusage; exit 0 ;;
      *)               die "unknown option: $1 (try --help)" ;;
    esac
  done
  [ -n "$MODE" ] || MODE=wsl
}

client_main() {
  parse_args "$@"
  mkdir -p "$HERE/.last-run"
  LOG="$HERE/.last-run/check-vps-$(date +%Y%m%d-%H%M%S).log"; : > "$LOG"
  case "$MODE" in
    ssh)
      command -v ssh >/dev/null 2>&1 || die "ssh not found"
      SSH_CMD=(ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=20 -o ServerAliveInterval=15 -o ServerAliveCountMax=40 -p "$PORT")
      [ -z "$KEY" ] || SSH_CMD+=(-i "$KEY" -o IdentitiesOnly=yes)
      # shellcheck disable=SC2206
      SSH_CMD+=(${VPS_SSH_EXTRA:-} "$SSH_USER@$HOST")
      [ "$YES" = 1 ] || die "this installs, repairs and then UNINSTALLS Synus on $HOST; use a throw-away VPS and add --yes"
      ;;
    wsl)   command -v wsl.exe >/dev/null 2>&1 || die "wsl.exe not found (use --host or --local)" ;;
    local) ;;
  esac
  [ -z "$HUB" ] || export VPS_HUB="$HUB"
  export VPS_INSTALL_ARGS="$INSTALL_ARGS"
  [ -z "$INSTALLER" ] || [ -f "$INSTALLER" ] || die "--installer: no such file $INSTALLER"
  [ -z "$OLD_INSTALLER" ] || [ -f "$OLD_INSTALLER" ] || die "--old-installer: no such file $OLD_INSTALLER"
  say "check-vps: target=$MODE${HOST:+ host=$HOST user=$SSH_USER port=$PORT}${MODE:+}$([ "$MODE" = wsl ] && echo " distro=$DISTRO") hub=${HUB:-none} log=$LOG"

  run_group conn "connect"
  if [ "$FAILS" -gt 0 ]; then say ""; say "RESULT: cannot reach or use the target; aborting. fails=$FAILS"; exit "$FAILS"; fi

  # Upload the installers (root-only files) for the groups that need them.
  if [ -n "$INSTALLER" ] && { want install || want repair; }; then tx_put "$INSTALLER" /root/.synus-vps-installer.sh || die "upload of --installer failed"; fi
  if [ -n "$OLD_INSTALLER" ] && want repair; then tx_put "$OLD_INSTALLER" /root/.synus-vps-old-installer.sh || die "upload of --old-installer failed"; fi

  want install   && run_group install
  want units     && run_group units
  want vault     && run_group vault
  want dirs      && run_group dirs
  want update    && run_group update
  want reboot    && do_reboot_group
  want repair    && run_group repair
  if want uninstall; then
    if [ "$NO_UNINSTALL" = 1 ]; then skip_group uninstall "--no-uninstall"; else run_group uninstall; fi
  fi
  # Remove the uploaded installers (unless uninstall already wiped /root files we do not own: they are ours).
  tx_root 'rm -f /root/.synus-vps-installer.sh /root/.synus-vps-old-installer.sh' >/dev/null 2>&1

  say ""
  say "RESULT: $PASSES passed, $FAILS failed, $SKIPS skipped   (log: $LOG)"
  [ "$FAILS" -gt 255 ] && FAILS=255
  exit "$FAILS"
}

# ---- entry point (last line: the whole file must be parsed before anything runs; stdin is the script on the target)
if [ "${1:-}" = __remote ]; then remote_main "${2:-}"; exit 0; fi
client_main "$@"
exit $?
