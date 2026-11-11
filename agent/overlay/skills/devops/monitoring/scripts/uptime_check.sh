#!/usr/bin/env bash
# Usage: uptime_check.sh <url> [expected_status=200]
# Prints: OK|FAIL <url> <status> <time_ms>. Exit 0 if OK, 1 if FAIL.
set -u
URL="${1:?usage: uptime_check.sh <url> [expected_status]}"
EXPECT="${2:-200}"
for attempt in 1 2 3; do
  OUT="$(curl -s -o /dev/null -L --max-time 10 -w '%{http_code} %{time_total}' "$URL" 2>/dev/null || echo '000 0')"
  CODE="${OUT%% *}"; SECS="${OUT##* }"
  MS="$(awk -v s="$SECS" 'BEGIN{printf "%d", s*1000}')"
  if [ "$CODE" = "$EXPECT" ]; then
    echo "OK $URL $CODE ${MS}ms"; exit 0
  fi
  sleep 3
done
echo "FAIL $URL $CODE ${MS}ms"
exit 1
