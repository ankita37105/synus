# Workflow: website uptime watch

**Purpose:** know within minutes when a site or service the user runs goes down, and say why.
**Skills:** monitoring, domain-ssl-setup, debugging.
**Trigger:** scheduled every 5-15 minutes (e.g. `*/10 * * * *`). Prefer a no-agent script job for the check itself and wake the agent only on failure, to save tokens.

## Inputs
List of URLs with expected status, services to check (`systemctl --user` units, docker containers), thresholds (disk 85%, TLS 14 days). Config in `~/synus/projects/monitor/targets.txt`; state in `~/synus/logs/monitor-state.json`.

## Steps per run
1. For each URL: `~/synus/bin/uptime_check.sh <url> <status>` (copy from the monitoring skill).
2. Check TLS expiry, disk, memory, service/container health.
3. Compare to saved state. Act only on transitions:
   - up -> down: diagnose once (service status, last 30 log lines, port listening, disk full, cert expired, DNS), try one safe remediation if permissions allow (restart the user service), recheck after 30 s, then alert.
   - down -> up: send a recovery note with downtime duration.
   - still down: remind at most hourly.
4. Update state; append a heartbeat line to `~/synus/logs/monitor.log`.

## Job prompt
"Run the uptime watch per overlay/workflows/website-uptime-watch.md. If every target is healthy and unchanged, output nothing except 'ok'. On a state change, send: what is affected, since when, first diagnosis, action taken, what I need from the user. Never print secrets."

## Quality bar
No alert on a single failed request (3 tries); restart limit one per incident; every alert states evidence; monitor liveness is visible in the heartbeat log.

## Report
Alerts only (down, recovered, warnings), each short and actionable.
