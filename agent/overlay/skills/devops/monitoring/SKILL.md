---
name: monitoring
description: "Monitor uptime, TLS expiry, disk, memory and service health on the VPS with simple scripts and the scheduler; alert the user."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [monitoring, uptime, alerts, health, tls, disk]
    related_skills: [domain-ssl-setup, backups, vps-deploy-caddy]
---

# Monitoring

Keep it small: a check script, a schedule, and an alert path. No heavy stacks unless asked.

## Checks
Use `scripts/uptime_check.sh <url> [expected_status]`: prints one line `OK|FAIL url status time_ms`, exits non-zero on failure (retries 2x to avoid blips, 10 s timeout).
```bash
~/synus/bin/uptime_check.sh https://app.example.com 200
```
Also check:
- TLS expiry: `echo | openssl s_client -connect host:443 -servername host 2>/dev/null | openssl x509 -noout -enddate` (warn under 14 days).
- Disk: `df -h / | awk 'NR==2{print $5}'` (warn over 85%).
- Memory/load: `free -m`, `uptime`.
- Services: `systemctl --user is-active <svc>`; `docker ps --filter health=unhealthy`.
- Logs: `journalctl --user -u <svc> --since "1 hour ago" -p err --no-pager | tail`.

## Schedule and alert
Use the scheduler (workflow `website-uptime-watch`): every 5-15 minutes run checks. Alert only on state change (down, recovered), not every failure, to avoid spamming the user. Keep state in `~/synus/logs/monitor-state.json`. An alert says: what failed, since when, last good time, first diagnosis (service status, last log lines), and the fix attempted. You may restart your own user service once automatically if permissions allow; otherwise ask.

## Quality bar
No false alarm on a single timeout; recovery notice sent; check output logged with timestamps; thresholds written in NOTES.md; the monitor itself is checked (a heartbeat line in the log each run).
