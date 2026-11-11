#!/bin/sh
# Run the Go engine (synus-hub) and the web-panel Vite dev server together.
# Vite proxies /api and /ws to the engine on localhost:8642.
# Ctrl-C stops both.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
DEV_DATA="${SYNUS_DATA_DIR:-$ROOT/.dev-data}"
mkdir -p "$DEV_DATA"

export SYNUS_ADDR="${SYNUS_ADDR:-:8642}"
export SYNUS_DATA_DIR="$DEV_DATA"
if [ -z "${SYNUS_MASTER_KEY:-}" ]; then
  keyfile="$DEV_DATA/master.key"
  [ -s "$keyfile" ] || "$ROOT/scripts/genkey.sh" > "$keyfile"
  SYNUS_MASTER_KEY=$(cat "$keyfile")
  export SYNUS_MASTER_KEY
fi
# synus-hub refuses to start without a >= 32-byte session-signing secret.
if [ -z "${SYNUS_TOKEN_SECRET:-}" ]; then
  secretfile="$DEV_DATA/token.secret"
  [ -s "$secretfile" ] || "$ROOT/scripts/genkey.sh" > "$secretfile"
  SYNUS_TOKEN_SECRET=$(cat "$secretfile")
  export SYNUS_TOKEN_SECRET
fi

command -v go >/dev/null 2>&1 || { echo "dev.sh: go not found" >&2; exit 1; }
command -v npm >/dev/null 2>&1 || { echo "dev.sh: npm not found" >&2; exit 1; }

[ -d "$ROOT/web-panel/node_modules" ] || (cd "$ROOT/web-panel" && npm install)

pids=""
cleanup() {
  trap '' INT TERM EXIT
  for p in $pids; do kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

echo "dev.sh: engine on $SYNUS_ADDR (data: $SYNUS_DATA_DIR), panel on http://localhost:5173"

(cd "$ROOT/engine-go" && exec go run -tags sqlite_fts5 ./cmd/synus-hub) &
pids="$pids $!"
(cd "$ROOT/web-panel" && exec npm run dev) &
pids="$pids $!"

# Exit as soon as either process dies, then clean up the other.
while :; do
  for p in $pids; do
    if ! kill -0 "$p" 2>/dev/null; then
      echo "dev.sh: process $p exited; shutting down" >&2
      exit 1
    fi
  done
  sleep 1
done
