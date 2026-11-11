#!/usr/bin/env bash
# run_job.sh NAME TIMEOUT_SECONDS COMMAND [ARGS...]
# Runs COMMAND with a non-blocking lock, a timeout, logging and a failure alert.
#   Log:        ~/synus/logs/NAME.log   (trimmed to ~4 MB when it passes 5 MB)
#   Heartbeat:  ~/synus/logs/NAME.last  ("ok|fail <iso-time> <exit>")
#   Alert:      if $SYNUS_ALERT_CMD is set it runs as: $SYNUS_ALERT_CMD "<message>"
#               only on ok->fail transitions, unless ALERT_EVERY_FAIL=1.
# Exit: the command's exit code; 0 if skipped because another run holds the lock.
set -uo pipefail

if [ "$#" -lt 3 ]; then
  echo "usage: $0 NAME TIMEOUT_SECONDS COMMAND [ARGS...]" >&2
  exit 2
fi
name="$1"
tmo="$2"
shift 2
if ! printf '%s' "$name" | grep -Eq '^[A-Za-z0-9._-]+$'; then
  echo "bad NAME: use letters, digits, dot, underscore, hyphen" >&2
  exit 2
fi

logdir="${SYNUS_LOG_DIR:-$HOME/synus/logs}"
mkdir -p "$logdir"
log="$logdir/$name.log"
last="$logdir/$name.last"
lock="$logdir/$name.lock"
export PATH="$HOME/.local/bin:$HOME/synus/bin:/usr/local/bin:/usr/bin:/bin:${PATH:-}"

if ! command -v flock >/dev/null 2>&1; then
  echo "flock not found (package util-linux); refusing to run without a lock" >&2
  exit 2
fi
exec 9>"$lock"
if ! flock -n 9; then
  echo "$(date -Is) [$name] skipped: previous run still holds the lock" >>"$log"
  exit 0
fi

prev="none"
[ -f "$last" ] && prev="$(cut -d' ' -f1 "$last")"

echo "$(date -Is) [$name] start: $*" >>"$log"
timeout --kill-after=30 "$tmo" "$@" >>"$log" 2>&1
rc=$?

if [ "$rc" -eq 0 ]; then
  echo "ok $(date -Is) 0" >"$last"
  echo "$(date -Is) [$name] ok" >>"$log"
else
  if [ "$rc" -eq 124 ]; then why="timed out after ${tmo}s"; else why="exit $rc"; fi
  echo "fail $(date -Is) $rc" >"$last"
  echo "$(date -Is) [$name] FAILED: $why" >>"$log"
  if [ -n "${SYNUS_ALERT_CMD:-}" ]; then
    if [ "$prev" != "fail" ] || [ "${ALERT_EVERY_FAIL:-0}" = "1" ]; then
      msg="Job $name failed ($why) on $(hostname). Log: $log"$'\n'"$(tail -n 20 "$log")"
      "$SYNUS_ALERT_CMD" "$msg" >>"$log" 2>&1 || echo "$(date -Is) [$name] alert command failed" >>"$log"
    fi
  fi
fi

size="$(stat -c %s "$log" 2>/dev/null || echo 0)"
if [ "$size" -gt 5242880 ]; then
  tail -c 4194304 "$log" >"$log.tmp" && mv "$log.tmp" "$log"
fi
exit "$rc"
