#!/bin/sh
# Run the Go engine (nx-hub) and the web-panel Vite dev server together.
# Vite proxies /api, /v1 and /ws to the engine on localhost:8080.
# Ctrl-C stops both.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
DEV_DATA="${NX_DATA_DIR:-$ROOT/.dev-data}"
mkdir -p "$DEV_DATA"

export NX_ADDR="${NX_ADDR:-:8080}"
export NX_DATA_DIR="$DEV_DATA"
if [ -z "${NX_MASTER_KEY:-}" ]; then
  keyfile="$DEV_DATA/master.key"
  [ -s "$keyfile" ] || "$ROOT/scripts/genkey.sh" > "$keyfile"
  NX_MASTER_KEY=$(cat "$keyfile")
  export NX_MASTER_KEY
fi
# nx-hub refuses to start without a >= 32-byte session-signing secret.
if [ -z "${NX_TOKEN_SECRET:-}" ]; then
  secretfile="$DEV_DATA/token.secret"
  [ -s "$secretfile" ] || "$ROOT/scripts/genkey.sh" > "$secretfile"
  NX_TOKEN_SECRET=$(cat "$secretfile")
  export NX_TOKEN_SECRET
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

echo "dev.sh: engine on $NX_ADDR (data: $NX_DATA_DIR), panel on http://localhost:5173"

(cd "$ROOT/engine-go" && exec go run -tags sqlite_fts5 ./cmd/nx-hub) &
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
