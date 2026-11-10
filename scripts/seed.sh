#!/bin/sh
# Create a demo user, grant credits, and add a sample thread via the API.
# Usage: scripts/seed.sh
# Env:   NX_API (default http://localhost:8080)
#        SEED_EMAIL (demo@nexus.local), SEED_PASSWORD (demo-password-123)
#        SEED_CREDITS_USD (10)
#        NX_DATA_DIR (if control.db is readable here and sqlite3 exists, credits
#                     are granted directly; otherwise via POST /api/billing/credits)
set -eu

API="${NX_API:-http://localhost:8080}"
EMAIL="${SEED_EMAIL:-demo@nexus.local}"
PASSWORD="${SEED_PASSWORD:-demo-password-123}"
CREDITS_USD="${SEED_CREDITS_USD:-10}"
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
DATA="${NX_DATA_DIR:-$ROOT/.dev-data}"

command -v curl >/dev/null 2>&1 || { echo "seed.sh: curl not found" >&2; exit 1; }

# Extract a top-level string field from a flat JSON body without jq.
json_field() {
  sed -n "s/.*\"$1\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" | head -n 1
}

creds="{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}"

echo "seed: waiting for $API/api/health"
i=0
until curl -fsS "$API/api/health" >/dev/null 2>&1; do
  i=$((i + 1))
  [ "$i" -le 30 ] || { echo "seed.sh: engine not reachable at $API" >&2; exit 1; }
  sleep 1
done

echo "seed: registering $EMAIL"
resp=$(curl -sS -X POST "$API/api/auth/register" -H 'Content-Type: application/json' -d "$creds" || true)
token=$(printf '%s' "$resp" | json_field token)
if [ -z "$token" ]; then
  echo "seed: register gave no token (user may exist); logging in"
  resp=$(curl -fsS -X POST "$API/api/auth/login" -H 'Content-Type: application/json' -d "$creds")
  token=$(printf '%s' "$resp" | json_field token)
fi
[ -n "$token" ] || { echo "seed.sh: could not obtain auth token" >&2; exit 1; }
auth="Authorization: Bearer $token"

micro=$((CREDITS_USD * 1000000))
if command -v sqlite3 >/dev/null 2>&1 && [ -f "$DATA/control.db" ]; then
  echo "seed: granting \$$CREDITS_USD credits in $DATA/control.db"
  sqlite3 "$DATA/control.db" \
    "UPDATE credits SET balance_microusd = balance_microusd + $micro WHERE user_id = (SELECT id FROM users WHERE email = '$EMAIL');"
else
  echo "seed: granting \$$CREDITS_USD credits via API"
  curl -fsS -X POST "$API/api/billing/credits" -H "$auth" -H 'Content-Type: application/json' \
    -d "{\"amount_microusd\":$micro}" >/dev/null
fi

echo "seed: creating sample thread"
thread=$(curl -fsS -X POST "$API/api/threads" -H "$auth" -H 'Content-Type: application/json' \
  -d '{"title":"Welcome to Nexus"}')
tid=$(printf '%s' "$thread" | json_field id)

if [ -n "$tid" ]; then
  curl -fsS -X POST "$API/api/threads/$tid/messages" -H "$auth" -H 'Content-Type: application/json' \
    -d '{"role":"user","content":"Hello Nexus! Summarize what you can do."}' >/dev/null 2>&1 || true
fi

echo "seed: done. login: $EMAIL / $PASSWORD (thread: ${tid:-unknown})"
