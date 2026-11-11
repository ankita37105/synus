#!/bin/sh
# Create a demo user, name its agent, and add a sample thread via the API.
# Usage: scripts/seed.sh
# Env:   SYNUS_API (default http://localhost:8080)
#        SEED_EMAIL (demo@synus.local), SEED_PASSWORD (demo-password-123)
set -eu

API="${SYNUS_API:-${NX_API:-http://localhost:8080}}"
EMAIL="${SEED_EMAIL:-demo@synus.local}"
PASSWORD="${SEED_PASSWORD:-demo-password-123}"

command -v curl >/dev/null 2>&1 || { echo "seed.sh: curl not found" >&2; exit 1; }

# Extract a top-level string field from a flat JSON body without jq.
json_field() {
  sed -n "s/.*\"$1\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" | head -n 1
}

reg="{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\",\"name\":\"Demo\"}"
creds="{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}"

echo "seed: waiting for $API/api/health"
i=0
until curl -fsS "$API/api/health" >/dev/null 2>&1; do
  i=$((i + 1))
  [ "$i" -le 30 ] || { echo "seed.sh: hub not reachable at $API" >&2; exit 1; }
  sleep 1
done

echo "seed: registering $EMAIL"
resp=$(curl -sS -X POST "$API/api/register" -H 'Content-Type: application/json' -d "$reg" || true)
token=$(printf '%s' "$resp" | json_field token)
if [ -z "$token" ]; then
  echo "seed: register gave no token (user may exist); logging in"
  resp=$(curl -fsS -X POST "$API/api/login" -H 'Content-Type: application/json' -d "$creds")
  token=$(printf '%s' "$resp" | json_field token)
fi
[ -n "$token" ] || { echo "seed.sh: could not obtain auth token" >&2; exit 1; }
auth="Authorization: Bearer $token"

echo "seed: naming the agent"
curl -fsS -X PUT "$API/api/agent" -H "$auth" -H 'Content-Type: application/json' \
  -d '{"name":"Synus","avatar":{"shape":"orb","color":"#2f7bff"}}' >/dev/null

echo "seed: creating sample thread"
thread=$(curl -fsS -X POST "$API/api/threads" -H "$auth" -H 'Content-Type: application/json' \
  -d '{"title":"Welcome to Synus","node_id":"demo-node"}')
tid=$(printf '%s' "$thread" | json_field id)

echo "seed: done. login: $EMAIL / $PASSWORD (thread: ${tid:-unknown})"
