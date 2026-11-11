#!/usr/bin/env bash
# Synus local end-to-end test: hub + synus-link + real synus-agent + stub LLM, no Docker, no real LLM.
# Run from Git Bash on Windows:   bash tests/e2e/run.sh
#
# Env knobs (all optional):
#   E2E_KEEP=1          keep the temp run dir (it is always kept on failure)
#   E2E_SKIP_BUILD=1    reuse binaries from the previous run (E2E_BIN_DIR)
#   E2E_BUILD_TRIES=N   rebuild attempts if the tree is mid-edit (default 4, 20 s apart)
#   E2E_WORKAROUNDS=default-provider
#                       get past known bug F1 (see FINDINGS.md) so the rest of the pipeline is still exercised
#   E2E_CLOUD=1         also run the cloud-mode scenario (hub-stored key, hub agent, no server/node)
#   E2E_CLOUD=only      run only the cloud-mode scenario (no synus-link build, no agent; ~1 minute)
#   E2E_CONNECTORS=1    also run the connectors scenario (fake remote MCP server + approvals); =only runs just that
#   E2E_MEDIA=1         also run the media scenario (image input, pptx, skills, read_file); =only runs just that
#   E2E_AGENT_REPO      default agent/ in this repo
#   E2E_AGENT_VENV      default <dev>/.venvs/synus-agent
# Logs of the last run are copied to tests/e2e/.last-run/ (git-ignored).
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
AGENT_REPO="${E2E_AGENT_REPO:-$REPO/agent}"
AGENT_VENV="${E2E_AGENT_VENV:-<dev>/.venvs/synus-agent}"
PY="$AGENT_VENV/Scripts/python.exe"
[ -x "$PY" ] || PY="$AGENT_VENV/bin/python"
[ -x "$PY" ] || { echo "e2e: agent venv python not found under $AGENT_VENV" >&2; exit 2; }
[ -f "$AGENT_REPO/scripts/synus/install_overlay.sh" ] || { echo "e2e: agent repo not found: $AGENT_REPO" >&2; exit 2; }

# ---- toolchain (Go + WinLibs gcc for CGO/sqlite) ----
export PATH="/c/Program Files/Go/bin:$PATH"
for d in "${LOCALAPPDATA:-}"/Microsoft/WinGet/Packages/BrechtSanders.WinLibs*/mingw64/bin; do
  [ -d "$d" ] && PATH="$PATH:$d"
done
command -v go >/dev/null || { echo "e2e: go not found" >&2; exit 2; }
command -v gcc >/dev/null || echo "e2e: WARNING gcc not found, the hub (CGO) build will likely fail" >&2
export CGO_ENABLED=1
GOFLAGS_BUILD="-buildvcs=false -tags=sqlite_fts5"

# ---- run dir ----
BASE_TMP="${TEMP:-${TMP:-/tmp}}"
RUN_DIR="$(cd "$BASE_TMP" && pwd)/synus-e2e-$$-$(date +%H%M%S)"
mkdir -p "$RUN_DIR/bin" "$RUN_DIR/logs"
winpath() { cygpath -m "$1" 2>/dev/null || echo "$1"; }
export E2E_RUN_DIR="$(winpath "$RUN_DIR")"
export E2E_BIN_DIR="${E2E_BIN_DIR:-$E2E_RUN_DIR/bin}"
export E2E_AGENT_REPO="$AGENT_REPO" E2E_AGENT_VENV="$AGENT_VENV"
BASH_EXE="$(command -v bash)"; export E2E_BASH="$(winpath "$BASH_EXE")"
export PYTHONIOENCODING=utf-8

RC=1
cleanup() {
  # driver already stops its children; this is the safety net (also covers Ctrl+C)
  if [ -f "$RUN_DIR/pids" ]; then
    while read -r pid; do
      [ -n "$pid" ] && taskkill //PID "$pid" //T //F >/dev/null 2>&1
    done < "$RUN_DIR/pids"
  fi
  mkdir -p "$HERE/.last-run"
  rm -rf "$HERE/.last-run/logs" 2>/dev/null
  cp -r "$RUN_DIR/logs" "$HERE/.last-run/logs" 2>/dev/null
  cp "$RUN_DIR/stub-requests.jsonl" "$HERE/.last-run/" 2>/dev/null
  cp "$RUN_DIR/cloud/stub-requests.jsonl" "$HERE/.last-run/cloud-stub-requests.jsonl" 2>/dev/null
  cp "$RUN_DIR/media/stub-requests.jsonl" "$HERE/.last-run/media-stub-requests.jsonl" 2>/dev/null
  cp "$RUN_DIR/node/synus-home/config.yaml" "$HERE/.last-run/node-config.yaml" 2>/dev/null
  cp "$RUN_DIR/node/synus-home/logs/agent.log" "$HERE/.last-run/logs/agent-internal.log" 2>/dev/null
  if [ "$RC" = 0 ] && [ -z "${E2E_KEEP:-}" ]; then
    rm -rf "$RUN_DIR"
  else
    echo "e2e: run dir kept: $RUN_DIR  (logs copied to tests/e2e/.last-run/)"
  fi
}
trap cleanup EXIT
trap 'RC=130; exit 130' INT TERM

# ---- build fresh (other people are editing the tree; retry a few times) ----
if [ -z "${E2E_SKIP_BUILD:-}" ]; then
  build() { # dir pkg out
    local tries="${E2E_BUILD_TRIES:-4}" i
    for i in $(seq 1 "$tries"); do
      if (cd "$REPO/$1" && GOFLAGS="$GOFLAGS_BUILD" go build -o "$3" "$2") >"$RUN_DIR/logs/build-$(basename "$2").log" 2>&1; then
        echo "e2e: built $2"; return 0
      fi
      echo "e2e: build of $2 failed (try $i/$tries); tail:"; tail -n 8 "$RUN_DIR/logs/build-$(basename "$2").log" | sed 's/^/    /'
      [ "$i" -lt "$tries" ] && sleep 20
    done
    return 1
  }
  build engine-go ./cmd/synus-hub "$E2E_BIN_DIR/synus-hub.exe" || { echo "e2e: hub does not build -> FINDING"; RC=3; exit 3; }
  if [ "${E2E_CLOUD:-}" != "only" ] && [ "${E2E_CONNECTORS:-}" != "only" ] && [ "${E2E_MEDIA:-}" != "only" ]; then
    build link ./cmd/synus-link "$E2E_BIN_DIR/synus-link.exe" || { echo "e2e: link does not build -> FINDING"; RC=3; exit 3; }
  fi
fi

# ---- drive ----
"$PY" -I -X utf8 -u "$HERE/driver.py"
RC=$?
exit $RC
