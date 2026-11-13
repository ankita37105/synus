#!/usr/bin/env bash
# Synus Agent preflight: check that this host can run the agent BEFORE installing anything.
# Plain shell tools only, no Python needed (Python is installed later by uv). See REQUIREMENTS.md.
#
# Usage: scripts/synus/preflight.sh [--json] [--online] [--install-dir DIR] [--port N] [--quiet]
#   --json         one JSON object on stdout: {"ok":bool,"failures":n,"warnings":n,"checks":[{name,status,detail}]}
#   --online       also probe the hosts the install downloads from (github.com, pypi.org, files.pythonhosted.org)
#   --install-dir  directory that must have free space (default: $SYNUS_INSTALL_DIR or /opt/synus-agent)
#   --port         API server port that should be free (default: $SYNUS_API_SERVER_PORT or 8650)
#   --quiet        print only WARN and FAIL lines
# Exit: 0 = no blocking problem (warnings allowed), 1 = at least one FAIL, 2 = bad usage.
# Statuses: OK, INFO, WARN (works, degraded), FAIL (the install would not work).
set -u

MIN_MEM_MB=900   # a "1 GB" VPS reports ~900-990 MiB MemTotal
MIN_DISK_MB=3072
MIN_GLIBC="2.28"
WANT_PY_MINOR="3.14"   # pyproject: every core dependency is gated python_version >= '3.14', and < 3.15
MIN_UV="0.11"

JSON=0; ONLINE=0; QUIET=0
INSTALL_DIR="${SYNUS_INSTALL_DIR:-/opt/synus-agent}"
PORT="${SYNUS_API_SERVER_PORT:-8650}"
while [ $# -gt 0 ]; do
  case "$1" in
    --json) JSON=1; shift ;;
    --online) ONLINE=1; shift ;;
    --quiet) QUIET=1; shift ;;
    --install-dir) INSTALL_DIR="${2:-}"; shift 2 ;;
    --port) PORT="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,12p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "preflight: unknown argument: $1" >&2; exit 2 ;;
  esac
done
case "$PORT" in ''|*[!0-9]*) echo "preflight: --port must be numeric" >&2; exit 2 ;; esac

FAILS=0; WARNS=0; ROWS=()
json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"; s="${s//\"/\\\"}"; s="${s//$'\n'/ }"; s="${s//$'\t'/ }"
  printf '%s' "$s"
}
record() { # status name detail
  case "$1" in FAIL) FAILS=$((FAILS+1)) ;; WARN) WARNS=$((WARNS+1)) ;; esac
  ROWS+=("$1|$2|$3")
  if [ "$JSON" = 0 ] && { [ "$QUIET" = 0 ] || [ "$1" = FAIL ] || [ "$1" = WARN ]; }; then
    printf '%-5s %-18s %s\n' "$1" "$2" "$3"
  fi
}
have() { command -v "$1" >/dev/null 2>&1; }
# version_ge A B: true when dotted version A >= B (numeric fields only)
version_ge() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -t. -k1,1n -k2,2n -k3,3n | head -n1)" = "$2" ]; }

# --- OS, architecture, libc ------------------------------------------------------------------------
OS="$(uname -s 2>/dev/null || echo unknown)"
ARCH="$(uname -m 2>/dev/null || echo unknown)"
if [ "$OS" != Linux ]; then
  record FAIL os "unsupported OS '$OS' (Synus nodes are Linux VPSes)"
else
  DISTRO="Linux"
  if [ -r /etc/os-release ]; then DISTRO="$(. /etc/os-release; echo "${PRETTY_NAME:-Linux}")"; fi
  record INFO os "$DISTRO"
fi
case "$ARCH" in
  x86_64|amd64|aarch64|arm64) record OK arch "$ARCH" ;;
  *) record FAIL arch "unsupported CPU architecture '$ARCH' (need x86_64 or aarch64)" ;;
esac

if [ "$OS" = Linux ]; then
  LIBC=glibc
  if have ldd && ldd --version 2>&1 | head -n1 | grep -qi musl; then LIBC=musl; fi
  if [ "$LIBC" = musl ]; then
    record FAIL libc "musl (Alpine) is not supported: use a glibc distro (Debian 11+, Ubuntu 20.04+, Rocky/Alma 8+)"
  else
    GLIBC_VER="$(getconf GNU_LIBC_VERSION 2>/dev/null | awk '{print $2}')"
    if [ -z "$GLIBC_VER" ]; then GLIBC_VER="$(ldd --version 2>/dev/null | head -n1 | grep -Eo '[0-9]+\.[0-9]+$')"; fi
    if [ -z "$GLIBC_VER" ]; then record WARN libc "could not determine glibc version (need >= $MIN_GLIBC)"
    elif version_ge "$GLIBC_VER" "$MIN_GLIBC"; then record OK libc "glibc $GLIBC_VER"
    else record FAIL libc "glibc $GLIBC_VER is older than $MIN_GLIBC (prebuilt wheels and CPython will not load)"; fi
    if [ -e /usr/lib/x86_64-linux-gnu/libstdc++.so.6 ] || [ -e /usr/lib/aarch64-linux-gnu/libstdc++.so.6 ] \
       || [ -e /usr/lib64/libstdc++.so.6 ] || [ -e /lib64/libstdc++.so.6 ] || [ -e /usr/lib/libstdc++.so.6 ]; then
      record OK libstdc++ present
    else
      record WARN libstdc++ "libstdc++.so.6 not found (package libstdc++6): the Node.js runtime for browser tools needs it"
    fi
  fi
fi

# --- privileges, init system -------------------------------------------------------------------------
if [ "$(id -u)" = 0 ]; then
  record INFO user "root (the installer can create the synus user)"
elif have sudo && sudo -n true 2>/dev/null; then
  record INFO user "non-root with passwordless sudo"
else
  record WARN user "not root and no passwordless sudo: cannot create a service user or systemd unit"
fi
if have systemctl && [ -d /run/systemd/system ]; then
  record OK systemd present
else
  record WARN systemd "no systemd: the agent cannot run as a service (synus-agent.service)"
fi

# --- tools -------------------------------------------------------------------------------------------------
for tool in bash curl tar gzip; do
  if have "$tool"; then record OK "tool:$tool" "$(command -v "$tool")"
  else record FAIL "tool:$tool" "missing (install the $tool package)"; fi
done
if have git; then
  record OK tool:git "$(git --version 2>/dev/null)"
else
  record WARN tool:git "missing: git-based tools and many skills need it (install the git package)"
fi
for pair in "rg:ripgrep, fast file search (the agent falls back to grep)" "ps:procps, process tools" \
            "xz:xz-utils" "tmux:tmux, interactive terminal sessions" "ffmpeg:ffmpeg, voice and media skills only"; do
  tool="${pair%%:*}"
  if have "$tool"; then record OK "tool:$tool" present
  else record INFO "tool:$tool" "not installed, optional: ${pair#*:}"; fi
done
if [ -d /etc/ssl/certs ] || [ -f /etc/pki/tls/certs/ca-bundle.crt ]; then
  record OK ca-certificates present
else
  record FAIL ca-certificates "no CA bundle found (install ca-certificates): every HTTPS call would fail"
fi
if have gcc || have cc; then
  record INFO compiler "present (only needed when a dependency has no prebuilt wheel)"
else
  record INFO compiler "none (not needed: uv.lock resolves to prebuilt wheels on x86_64/aarch64 glibc)"
fi

# --- uv and Python -------------------------------------------------------------------------------------------
if have uv; then
  UV_VER="$(uv --version 2>/dev/null | awk '{print $2}')"
  if [ -n "$UV_VER" ] && version_ge "$UV_VER" "$MIN_UV"; then record OK uv "uv $UV_VER"
  else record WARN uv "uv ${UV_VER:-unknown} is older than $MIN_UV: the installer should install its own"; fi
  PYBIN="$(uv python find --managed-python --no-project "$WANT_PY_MINOR" 2>/dev/null)"
  if [ -n "$PYBIN" ]; then
    record OK python "uv-managed CPython $WANT_PY_MINOR at $PYBIN"
  else
    record INFO python "no uv-managed CPython $WANT_PY_MINOR yet: 'uv python install $WANT_PY_MINOR' will fetch it"
  fi
else
  record INFO uv "not installed: the installer must install uv first (see REQUIREMENTS.md)"
fi
if [ -n "${SYNUS_PYTHON:-}" ]; then
  PYV="$("$SYNUS_PYTHON" -c 'import sys; print("%d.%d" % sys.version_info[:2])' 2>/dev/null)"
  if [ -z "$PYV" ]; then record FAIL SYNUS_PYTHON "$SYNUS_PYTHON is not runnable"
  elif [ "$PYV" = "$WANT_PY_MINOR" ]; then record OK SYNUS_PYTHON "$SYNUS_PYTHON is $PYV"
  else record FAIL SYNUS_PYTHON "$SYNUS_PYTHON is $PYV; the agent needs CPython $WANT_PY_MINOR (core dependencies are gated python_version >= 3.14, below 3.15)"; fi
fi

# --- resources -------------------------------------------------------------------------------------------------
if [ -r /proc/meminfo ]; then
  MEM_MB=$(( $(awk '/^MemTotal:/ {print $2}' /proc/meminfo) / 1024 ))
  SWAP_MB=$(( $(awk '/^SwapTotal:/ {print $2}' /proc/meminfo) / 1024 ))
  if [ "$MEM_MB" -ge "$MIN_MEM_MB" ]; then record OK memory "${MEM_MB} MiB RAM, ${SWAP_MB} MiB swap"
  elif [ $((MEM_MB + SWAP_MB)) -ge "$MIN_MEM_MB" ]; then record WARN memory "${MEM_MB} MiB RAM + ${SWAP_MB} MiB swap: runs, but slowly while installing"
  else record FAIL memory "${MEM_MB} MiB RAM, ${SWAP_MB} MiB swap: need at least ${MIN_MEM_MB} MiB (add swap)"; fi
fi
CHECK_DIR="$INSTALL_DIR"
while [ -n "$CHECK_DIR" ] && [ ! -d "$CHECK_DIR" ] && [ "$CHECK_DIR" != / ]; do CHECK_DIR="$(dirname "$CHECK_DIR")"; done
FREE_KB="$(df -Pk "${CHECK_DIR:-/}" 2>/dev/null | awk 'NR==2 {print $4}')"
if [ -n "$FREE_KB" ]; then
  FREE_MB=$((FREE_KB / 1024))
  if [ "$FREE_MB" -ge "$MIN_DISK_MB" ]; then record OK disk "${FREE_MB} MiB free for $INSTALL_DIR"
  else record FAIL disk "${FREE_MB} MiB free for $INSTALL_DIR, need ${MIN_DISK_MB} MiB (CPython, wheels, two bundle versions for rollback)"; fi
fi
TMP_DIR="${TMPDIR:-/tmp}"
if [ -w "$TMP_DIR" ]; then record OK tmp "$TMP_DIR writable"; else record FAIL tmp "$TMP_DIR is not writable"; fi

# --- port ----------------------------------------------------------------------------------------------------------
PORT_BUSY=""
if have ss; then
  ss -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]${PORT}\$" && PORT_BUSY=1
elif have netstat; then
  netstat -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]${PORT}\$" && PORT_BUSY=1
fi
if [ -n "$PORT_BUSY" ]; then
  record WARN port "TCP $PORT is already listening (fine when upgrading a running agent, otherwise pick another port)"
else
  record OK port "TCP $PORT is free (the agent binds 127.0.0.1 only)"
fi

# --- network (opt-in) --------------------------------------------------------------------------------------------
if [ "$ONLINE" = 1 ] && have curl; then
  for url in https://github.com https://pypi.org/simple/ https://files.pythonhosted.org; do
    if curl -fsS -o /dev/null -I --max-time 15 "$url" 2>/dev/null; then record OK "net:${url#https://}" reachable
    else record FAIL "net:${url#https://}" "unreachable: the install downloads CPython and wheels from here"; fi
  done
fi

# --- report ------------------------------------------------------------------------------------------------------------
if [ "$JSON" = 1 ]; then
  if [ "$FAILS" = 0 ]; then OKV=true; else OKV=false; fi
  printf '{"ok":%s,"failures":%d,"warnings":%d,"checks":[' "$OKV" "$FAILS" "$WARNS"
  first=1
  for row in "${ROWS[@]}"; do
    status="${row%%|*}"; rest="${row#*|}"; name="${rest%%|*}"; detail="${rest#*|}"
    if [ "$first" = 1 ]; then first=0; else printf ','; fi
    printf '{"name":"%s","status":"%s","detail":"%s"}' "$(json_escape "$name")" "$status" "$(json_escape "$detail")"
  done
  printf ']}\n'
else
  echo "preflight: $FAILS failure(s), $WARNS warning(s)"
fi
[ "$FAILS" = 0 ]
