#!/usr/bin/env bash
# Synus real-install smoke test on WSL Ubuntu-24.04 (plan U24). Run from Git Bash on Windows:
#
#   bash tests/vps/run-wsl.sh                    full run: steps 1-10 (about 1 hour; installs twice, updates, reboots)
#   VPS_STAGE=prep bash tests/vps/run-wsl.sh     build + start the hub only
#   VPS_STAGE=install bash tests/vps/run-wsl.sh  build + hub + the one-line install (step 1) only
#
# Env knobs:
#   VPS_DISTRO=Ubuntu-24.04      the distro that runs the hub and node 1
#   VPS_NODE2=distro|skip        distro (default): node 2 is a clone distro (SynusVPS-Node2, made once with
#                                wsl --export/--import of VPS_DISTRO, re-imported fresh every run) running sshd on
#                                :2222; WSL distros share one network namespace, so the hub reaches it on 127.0.0.1
#   VPS_NODE2_FRESH=0            reuse the node-2 distro as it is (default 1: re-import from the base tar)
#   VPS_HUB_SCHEME=https|http    https (default): hub behind a dev-CA TLS front at https://localhost:8443;
#                                http: plain http://127.0.0.1:18642 (the installer's --insecure-dev http path)
#   VPS_SKIP_BUILD=1             reuse the hub binary and releases built last time
# Exit: 0 pass, 1 a check failed, 2 driver crash, 3 setup/build failed.
# Logs: tests/vps/.last-run/ (git-ignored). Nothing here edits product code.
set -uo pipefail
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*'

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
DISTRO="${VPS_DISTRO:-Ubuntu-24.04}"
NODE2_DISTRO="SynusVPS-Node2"
NODE2="${VPS_NODE2:-distro}"
STAGE="${VPS_STAGE:-full}"
WIN_REPO="$(cygpath -m "$REPO")"                       # e.g. C:/path/to/Synus
WSL_REPO="/mnt/$(printf '%s' "${WIN_REPO:0:1}" | tr 'A-Z' 'a-z')${WIN_REPO:2}"   # e.g. /mnt/c/path/to/Synus
STORE="$(cygpath -m "${LOCALAPPDATA:-$HOME/AppData/Local}")/synus-vps"
OUT="$HERE/.last-run"
mkdir -p "$OUT"

log() { printf '[run-wsl %s] %s\n' "$(date +%H:%M:%S)" "$*"; }
# wsl.exe prints UTF-16 for its own messages; strip NULs so they stay readable.
w() { local d="$1"; shift; wsl.exe -d "$d" -u root -- "$@" 2>&1 | tr -d '\0'; return "${PIPESTATUS[0]}"; }
wa() { w "$DISTRO" "$@"; }
start_distro() { # the VM sometimes times out at creation when the host is short on memory: retry
  local d="$1" i
  for i in 1 2 3; do
    if w "$d" true >/dev/null 2>&1; then return 0; fi
    log "starting $d failed (try $i/3); wsl --shutdown and retry"
    wsl.exe --shutdown >/dev/null 2>&1; sleep 5
  done
  return 1
}
WSL_ENV="VPS_HUB_SCHEME=${VPS_HUB_SCHEME:-https} VPS_SKIP_BUILD=${VPS_SKIP_BUILD:-} VPS_NODE2=$NODE2"
PY=/opt/synus-vps/venv/bin/python

collect() {
  wa bash -c "rm -rf '$WSL_REPO/tests/vps/.last-run/wsl'; mkdir -p '$WSL_REPO/tests/vps/.last-run/wsl';
    cp -r /var/lib/synus-vps-test/run/logs /var/lib/synus-vps-test/run/results-*.json /var/lib/synus-vps-test/run/stub-*.jsonl \
      '$WSL_REPO/tests/vps/.last-run/wsl/' 2>/dev/null;
    journalctl -u 'synus*' --no-pager -o short-iso > '$WSL_REPO/tests/vps/.last-run/wsl/journal-synus.txt' 2>/dev/null;
    cp /var/log/synus-install.log '$WSL_REPO/tests/vps/.last-run/wsl/' 2>/dev/null; true" >/dev/null
  # journal dumps and the install log never hold secrets if the product is right; the driver checks that.
  log "logs in tests/vps/.last-run/"
}

# ---- 1. distro + toolchain
start_distro "$DISTRO" || { log "cannot start $DISTRO"; exit 3; }
out="$(wa bash "$WSL_REPO/tests/vps/setup-wsl.sh")"; rc=$?
printf '%s\n' "$out" | sed 's/^/  /'
[ "$rc" = 0 ] || { log "setup-wsl.sh failed"; exit 3; }
if printf '%s' "$out" | grep -q RESTART_NEEDED; then
  log "restarting $DISTRO for systemd"; wsl.exe --terminate "$DISTRO" >/dev/null 2>&1; start_distro "$DISTRO" || exit 3
fi

# ---- 2. node-2 distro (clone made before anything is installed on node 1)
if [ "$NODE2" = distro ] && [ "$STAGE" = full ]; then
  mkdir -p "$STORE"
  if [ ! -f "$STORE/node2-base.tar" ]; then
    log "exporting $DISTRO as the node-2 base (one time, a few minutes)"
    wa bash -c 'systemctl stop "synus*" 2>/dev/null; true' >/dev/null
    wsl.exe --export "$DISTRO" "$STORE/node2-base.tar" 2>&1 | tr -d '\0' || { log "export failed"; exit 3; }
    start_distro "$DISTRO" || exit 3
  fi
  if [ "${VPS_NODE2_FRESH:-1}" = 1 ] || ! wsl.exe -l -q 2>/dev/null | tr -d '\0' | grep -qx "$NODE2_DISTRO"; then
    wsl.exe --unregister "$NODE2_DISTRO" >/dev/null 2>&1
    log "importing $NODE2_DISTRO"
    wsl.exe --import "$NODE2_DISTRO" "$STORE/node2" "$STORE/node2-base.tar" --version 2 2>&1 | tr -d '\0' || { log "import failed"; exit 3; }
  fi
  start_distro "$NODE2_DISTRO" || { log "cannot start $NODE2_DISTRO"; exit 3; }
  # The clone carries node 1's synus install if the base was exported late: wipe it (best effort).
  w "$NODE2_DISTRO" bash "$WSL_REPO/tests/vps/node2-clean.sh" >/dev/null
  wa bash -c 'systemctl disable --now ssh.socket ssh.service >/dev/null 2>&1; true'
  w "$NODE2_DISTRO" bash -c 'systemctl daemon-reload; systemctl enable --now ssh.socket >/dev/null 2>&1 || systemctl enable --now ssh.service' >/dev/null
  # a distro with no attached session is stopped after a few seconds, taking its sshd with it: hold one open
  wsl.exe -d "$NODE2_DISTRO" -u root -- sleep 86400 >/dev/null 2>&1 &
  KEEP2=$!; trap 'kill "$KEEP2" 2>/dev/null; wsl.exe --terminate "$NODE2_DISTRO" >/dev/null 2>&1' EXIT
fi

# ---- 3. build + hub (WSL-local copy of the tracked + untracked-not-ignored files; never .env/.secrets)
( cd "$REPO" && git ls-files -z --cached --others --exclude-standard -- agent engine-go link deploy scripts tests connectors-catalog \
    | tr '\0' '\n' | grep -Ev '(^|/)\.env$|^\.secrets/|/\.last-run/' | tr '\n' '\0' ) > "$OUT/files.lst"
if [ -z "${VPS_SKIP_BUILD:-}" ]; then
  log "streaming $(tr -cd '\0' < "$OUT/files.lst" | wc -c) files into WSL with tar"
  wa bash -c 'rm -rf /opt/synus-vps/src.staged; mkdir -p /opt/synus-vps/src.staged' >/dev/null
  ( cd "$REPO" && tar -c --null -T "$OUT/files.lst" 2>/dev/null ) | wsl.exe -d "$DISTRO" -u root -- tar -x -C /opt/synus-vps/src.staged 2>&1 | tr -d '\0'
fi
wa bash -c "$WSL_ENV bash '$WSL_REPO/tests/vps/wsl-prepare.sh' '$WSL_REPO' '$WSL_REPO/tests/vps/.last-run/files.lst'" | tee "$OUT/prepare.log"
[ "${PIPESTATUS[0]}" = 0 ] || { log "prepare failed"; collect; exit 3; }
if [ "$NODE2" = distro ] && [ "$STAGE" = full ]; then
  # node 2 must trust the dev CA too (hub https + stub LLMs)
  wa cat /var/lib/synus-vps-test/ca/ca.pem | w "$NODE2_DISTRO" bash -c 'cat > /usr/local/share/ca-certificates/synus-vps-test.crt && update-ca-certificates >/dev/null' >/dev/null
fi
[ "$STAGE" = prep ] && { log "VPS_STAGE=prep: hub is up"; collect; exit 0; }

# ---- 4. phase 1 (steps 1-7)
P1_ENV="$WSL_ENV"; [ "$STAGE" = install ] && P1_ENV="$P1_ENV VPS_STOP_AFTER=install"
wa bash -c "$P1_ENV $PY -u '$WSL_REPO/tests/vps/driver.py' phase1" | tee "$OUT/phase1.log"
RC1=${PIPESTATUS[0]}
[ "$STAGE" = install ] && { collect; exit "$RC1"; }

# ---- 5. reboot (wsl --terminate), phase 2 (reboot check, uninstall, journal)
log "rebooting $DISTRO (wsl --terminate)"
wsl.exe --terminate "$DISTRO" >/dev/null 2>&1
sleep 3
start_distro "$DISTRO" || { log "cannot restart $DISTRO"; exit 3; }
wa bash -c "$WSL_ENV $PY -u '$WSL_REPO/tests/vps/driver.py' phase2" | tee "$OUT/phase2.log"
RC2=${PIPESTATUS[0]}

RC3=0
if [ "$NODE2" = distro ]; then
  wa cat /var/lib/synus-vps-test/run/state.json |
    w "$NODE2_DISTRO" bash -c 'mkdir -p /var/lib/synus-vps-test/run && umask 077 && cat > /var/lib/synus-vps-test/run/state.json' >/dev/null
  w "$NODE2_DISTRO" bash -c "$PY -u '$WSL_REPO/tests/vps/driver.py' local-check /var/lib/synus-vps-test/run/state.json" | tee "$OUT/node2-check.log"
  RC3=${PIPESTATUS[0]}
  w "$NODE2_DISTRO" bash -c 'rm -f /var/lib/synus-vps-test/run/state.json' >/dev/null
fi
collect
for rc in "$RC1" "$RC2" "$RC3"; do [ "$rc" = 2 ] && exit 2; done
for rc in "$RC1" "$RC2" "$RC3"; do [ "$rc" != 0 ] && exit 1; done
log "all steps passed"
exit 0
