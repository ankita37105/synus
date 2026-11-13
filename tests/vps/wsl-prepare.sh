#!/usr/bin/env bash
# Build and start the test hub INSIDE WSL (root). Called by run-wsl.sh; safe to re-run.
#
#   bash wsl-prepare.sh <repo-on-/mnt/c> <file-list (NUL separated, repo relative)>
#
# 1. copies the listed files of the Windows checkout to $SRC (WSL-local ext4, much faster than /mnt/c)
#    and makes it a throwaway git repo (build_bundle.sh lists files with `git ls-files`)
# 2. builds the Linux hub with CGO + -tags sqlite_fts5
# 3. builds two releases with scripts/release/build_local.sh (which runs agent/scripts/synus/build_bundle.sh
#    and cross-builds synus-link): v1 is published in SYNUS_BUNDLE_DIR, v2 (same agent tree, different
#    version id) is kept aside for the update/rollback step
# 4. dev CA (trusted system-wide via update-ca-certificates), cert for localhost/127.0.0.1/::1
# 5. systemd units (they come back after `wsl --terminate`): vpstest-hub, vpstest-tls (https front),
#    vpstest-stub@<name> (tests/e2e/stub_llm.py, one instance per scripted tool command)
#
# Env: VPS_HUB_SCHEME=https|http (default https: public URL https://localhost:8443 through the TLS front;
#      http: public URL http://127.0.0.1:18642, the installer's --insecure-dev path)
#      VPS_SKIP_BUILD=1 reuse the binaries and releases of the previous run
#      VPS_RESET=1 wipe the hub data (default 1; the driver registers a fresh admin every run)
set -euo pipefail

REPO_WIN="${1:?repo path}"
FILELIST="${2:?file list}"
SRC=/opt/synus-vps/src
BIN=/opt/synus-vps/bin
VAR=/var/lib/synus-vps-test
ETC=/etc/synus-vps
REL1="$VAR/release-v1"
REL2="$VAR/release-v2"
BUNDLES="$VAR/bundles"
HUB_PORT=18642
TLS_PORT=8443
SCHEME="${VPS_HUB_SCHEME:-https}"
export PATH="/usr/local/go/bin:$PATH" GOFLAGS="-buildvcs=false" GOTOOLCHAIN=local
export GOCACHE=/opt/synus-vps/gocache GOMODCACHE=/opt/synus-vps/gomod

log() { printf '[vps-prepare %s] %s\n' "$(date +%H:%M:%S)" "$*"; }
die() { printf '[vps-prepare] FATAL: %s\n' "$*" >&2; exit 3; }
[ "$(id -u)" -eq 0 ] || die "run as root"
[ "$(ps -p 1 -o comm=)" = systemd ] || die "systemd is not PID 1 (run setup-wsl.sh, then wsl --terminate)"
mkdir -p "$SRC" "$BIN" "$VAR" "$ETC" "$VAR/run/logs"

# ---- 1. source copy
if [ -z "${VPS_SKIP_BUILD:-}" ]; then
  log "copying $(tr -cd '\0' < "$FILELIST" | wc -c) files from $REPO_WIN to $SRC"
  rm -rf "$SRC.new"
  if [ -d /opt/synus-vps/src.staged ]; then
    mv /opt/synus-vps/src.staged "$SRC.new"   # streamed in by run-wsl.sh with tar (rsync over /mnt/c is far too slow)
  else
    mkdir -p "$SRC.new"
    rsync -a --from0 --files-from="$FILELIST" "$REPO_WIN/" "$SRC.new/" 2> "$VAR/run/logs/rsync.err" ||
      log "rsync reported errors (files deleted mid-copy?): $(tail -n 3 "$VAR/run/logs/rsync.err" | tr '\n' ' ')"
  fi
  rm -rf "$SRC"
  mv "$SRC.new" "$SRC"
  ( cd "$SRC" && git init -q && git add -A >/dev/null 2>&1 ) || die "git init of the copy failed"
fi

# ---- 2. hub
build_retry() { # name dir cmd...
  local name="$1" dir="$2" i; shift 2
  for i in 1 2 3; do
    if ( cd "$dir" && "$@" ) > "$VAR/run/logs/build-$name.log" 2>&1; then log "built $name"; return 0; fi
    log "build of $name failed (try $i/3):"; tail -n 12 "$VAR/run/logs/build-$name.log" | sed 's/^/    /'
    [ "$i" -lt 3 ] && sleep 20
  done
  return 1
}
if [ -z "${VPS_SKIP_BUILD:-}" ]; then
  build_retry synus-hub "$SRC/engine-go" env CGO_ENABLED=1 go build -tags sqlite_fts5 -o "$BIN/synus-hub" ./cmd/synus-hub ||
    die "hub does not build (see $VAR/run/logs/build-synus-hub.log)"
  # ---- 3. releases (v1 published, v2 kept for the update step)
  rm -rf "$REL1" "$REL2"
  build_retry release-v1 "$SRC" env SOURCE_COMMIT=0000000a11ce bash scripts/release/build_local.sh --out "$REL1" ||
    die "release v1 does not build (see $VAR/run/logs/build-release-v1.log)"
  build_retry release-v2 "$SRC" env SOURCE_COMMIT=0000000b0b00 bash scripts/release/build_local.sh --out "$REL2" ||
    die "release v2 does not build (see $VAR/run/logs/build-release-v2.log)"
fi
[ -x "$BIN/synus-hub" ] || die "no hub binary"
[ -f "$REL1/manifest.json" ] || die "no release v1"

# ---- 4. dev CA + cert
CA="$VAR/ca"
if [ ! -s "$CA/ca.pem" ]; then
  mkdir -p "$CA"; chmod 700 "$CA"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 30 \
    -subj "/CN=Synus VPS smoke test CA" -keyout "$CA/ca-key.pem" -out "$CA/ca.pem" \
    -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -subj "/CN=localhost" \
    -keyout "$CA/host-key.pem" -out "$CA/host.csr" 2>/dev/null
  printf 'subjectAltName=DNS:localhost,IP:127.0.0.1,IP:::1\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\n' > "$CA/ext.cnf"
  openssl x509 -req -in "$CA/host.csr" -CA "$CA/ca.pem" -CAkey "$CA/ca-key.pem" -CAcreateserial -days 30 \
    -extfile "$CA/ext.cnf" -out "$CA/host.pem" 2>/dev/null
  chmod 600 "$CA"/*key.pem
fi
cp "$CA/ca.pem" /usr/local/share/ca-certificates/synus-vps-test.crt
update-ca-certificates >/dev/null 2>&1 || die "update-ca-certificates failed"

# ---- 5. units
if [ "${VPS_RESET:-1}" = 1 ]; then
  systemctl stop vpstest-hub.service 2>/dev/null || true
  rm -rf "$VAR/hub" "$BUNDLES"
fi
mkdir -p "$VAR/hub" "$BUNDLES"
if [ ! -f "$BUNDLES/manifest.json" ]; then cp -a "$REL1/." "$BUNDLES/"; fi
for d in "$BUNDLES" "$REL1" "$REL2"; do   # newest installer/uninstaller from the tree (also covers VPS_SKIP_BUILD runs)
  [ -d "$d" ] || continue
  cp "$REPO_WIN/deploy/node/install.sh" "$d/install.sh"; cp "$REPO_WIN/deploy/node/uninstall.sh" "$d/uninstall.sh"
done
if [ "$SCHEME" = https ]; then PUBLIC="https://localhost:${TLS_PORT}"; else PUBLIC="http://127.0.0.1:${HUB_PORT}"; fi
if [ ! -s "$ETC/token-secret" ]; then ( umask 077; head -c 32 /dev/urandom | base64 > "$ETC/token-secret" ); fi
cat > "$ETC/hub.env" <<EOF
SYNUS_ADDR=127.0.0.1:${HUB_PORT}
SYNUS_DATA_DIR=${VAR}/hub
SYNUS_PUBLIC_URL=${PUBLIC}
SYNUS_BUNDLE_DIR=${BUNDLES}
SYNUS_BUILTIN_BUNDLE_DIR=${VAR}/no-builtin
SYNUS_ALLOW_PRIVATE_HOSTS=1
SYNUS_ADMIN_EMAILS=admin@vps.test
SYNUS_TOKEN_SECRET=$(cat "$ETC/token-secret")
EOF
chmod 600 "$ETC/hub.env"

cat > /etc/systemd/system/vpstest-hub.service <<EOF
[Unit]
Description=Synus VPS smoke test hub
After=network-online.target
[Service]
EnvironmentFile=${ETC}/hub.env
ExecStart=${BIN}/synus-hub
Restart=always
RestartSec=2
[Install]
WantedBy=multi-user.target
EOF
cat > /etc/systemd/system/vpstest-tls.service <<EOF
[Unit]
Description=Synus VPS smoke test TLS front (https://localhost:${TLS_PORT} -> hub)
After=vpstest-hub.service
[Service]
ExecStart=/usr/bin/python3 -u ${SRC}/tests/vps/tls_proxy.py --port ${TLS_PORT} --upstream 127.0.0.1:${HUB_PORT} --cert ${CA}/host.pem --key ${CA}/host-key.pem
Restart=always
RestartSec=2
[Install]
WantedBy=multi-user.target
EOF
cat > /etc/systemd/system/vpstest-stub@.service <<EOF
[Unit]
Description=Synus VPS smoke test stub LLM %i
[Service]
EnvironmentFile=${ETC}/stub-%i.env
ExecStart=/usr/bin/python3 -u ${SRC}/tests/e2e/stub_llm.py --port \${PORT} --log ${VAR}/run/stub-%i.jsonl --model stub-model --tool-command \${TOOL_CMD} --tls-cert ${CA}/host.pem --tls-key ${CA}/host-key.pem
Restart=always
RestartSec=2
[Install]
WantedBy=multi-user.target
EOF

# One stub per scripted tool call (the stub is stateless: one terminal call, then a final answer).
# The commands run as the `synus` user on the node (~ = /home/synus).
write_stub() { # name port command
  printf 'PORT=%s\nTOOL_CMD="%s"\n' "$2" "$3" > "$ETC/stub-$1.env"
}
write_stub file  18701 'mkdir -p ~/synus/projects/demo && echo hello > ~/synus/projects/demo/hello.txt && id -un > ~/synus/projects/demo/whoami.txt && printf report > ~/synus/projects/demo/vps-report.txt && (synus-send-file ~/synus/projects/demo/vps-report.txt || true)'
write_stub danger 18702 'rm -rf ~/synus/projects/demo/approve-me && echo removed > ~/synus/projects/demo/approval-ran.txt'
write_stub sleep 18703 'sleep 240 && echo late > ~/synus/projects/demo/late.txt'
write_stub steer 18704 'sleep 25 && echo steered > ~/synus/projects/demo/steer.txt'
STUBS="file danger sleep steer"

systemctl daemon-reload
UNITS="vpstest-hub.service"
[ "$SCHEME" = https ] && UNITS="$UNITS vpstest-tls.service"
for s in $STUBS; do UNITS="$UNITS vpstest-stub@$s.service"; done
systemctl enable $UNITS >/dev/null 2>&1
systemctl restart $UNITS
[ "$SCHEME" = https ] || systemctl disable --now vpstest-tls.service >/dev/null 2>&1 || true

ok=0
for _ in $(seq 1 90); do
  if curl -fsS "$PUBLIC/api/health" >/dev/null 2>&1; then ok=1; break; fi
  sleep 1
done
[ "$ok" = 1 ] || { journalctl -u vpstest-hub -n 30 --no-pager; die "hub not healthy at $PUBLIC"; }
for s in $STUBS; do
  port="$(sed -n 's/^PORT=//p' "$ETC/stub-$s.env")"
  curl -fsS "https://127.0.0.1:$port/v1/models" >/dev/null 2>&1 || die "stub $s not up on $port"
done
cat > "$VAR/env.json" <<EOF
{"hub": "$PUBLIC", "hub_internal": "http://127.0.0.1:${HUB_PORT}", "scheme": "$SCHEME",
 "ca": "$CA/ca.pem", "release_v1": "$REL1", "release_v2": "$REL2", "bundles": "$BUNDLES", "src": "$SRC",
 "stubs": {"file": 18701, "danger": 18702, "sleep": 18703, "steer": 18704}}
EOF
log "hub up at $PUBLIC (bundle $(jq -r .agent.version "$BUNDLES/manifest.json")); stubs: $STUBS"
