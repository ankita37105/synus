---
name: scheduled-job-design
description: "Design recurring jobs (scheduler, cron or systemd timers) that are idempotent, locked, logged and alert on failure. Use for any repeating task."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [cron, scheduler, systemd-timer, idempotency, alerts, automation, jobs]
    related_skills: [monitoring, backups, web-scraping-respectful, api-integration-webhooks]
---

# Scheduled job design

Use when the user wants something to happen on a schedule: daily reports, syncs, scrapes, backups, reminders, cleanups.

## 1. Inputs to ask for
- What the job does and its output (file, message, DB rows), in one sentence.
- Schedule and timezone (`timedatectl | grep 'Time zone'` shows the server's). "Every weekday 08:00 Europe/Berlin" beats "every morning".
- Who gets alerted on failure and how (Synus notification, Telegram/Discord via a vault label, email).
- Acceptable lateness, and whether missed runs must be caught up.

## 2. Pick the mechanism
| Need | Use |
|---|---|
| The job needs the agent to think (summarise, decide, write) | Built-in scheduler: `cronjob_manage` tool or `/cron`. Self-contained prompt, attach skills. |
| Deterministic script | `systemd --user` timer (preferred: journal logs, `Persistent=true` catches up missed runs) |
| Simple script, no systemd user session | `crontab -e` as `synus` |

Never use root crontabs or `/etc/cron.d` without asking.

## 3. Write the job as a script
Put it at `~/synus/projects/<slug>/jobs/<job>.sh` (or `.py`). Rules:
- **Idempotent**: running twice gives the same result. Upsert by key, write to a temp file then `mv` (atomic), keep a watermark or processed-IDs file (`state/last_run.json`). Never append blindly.
- **Locked**: no overlapping runs (`flock -n`; the helper does this).
- **Bounded**: a timeout around the work and a cap on items per run.
- **Explicit environment**: cron and systemd have a minimal `PATH` and no shell profile. Use absolute paths, `cd` to the project, load `.env` (mode 600) if needed.
- **Meaningful exit codes**: 0 ok, non-zero failure. `set -euo pipefail` in bash.
- **Secrets**: read from the vault by label inside the script or via `synus-secrets run <label> -- <cmd>`, never in the crontab line, unit file or job prompt.

Helper wrapper (lock + timeout + log + heartbeat + failure alert):
```bash
mkdir -p ~/synus/bin && cp <skill_dir>/scripts/run_job.sh ~/synus/bin/ && chmod +x ~/synus/bin/run_job.sh
~/synus/bin/run_job.sh <slug>-<job> 1800 ~/synus/projects/<slug>/jobs/<job>.sh   # test by hand first
cat ~/synus/logs/<slug>-<job>.last
```
It logs to `~/synus/logs/<name>.log`, writes `~/synus/logs/<name>.last` (`ok|fail <time> <exit>`), and on an ok->fail transition runs `$SYNUS_ALERT_CMD "<message>"` if set (for example `~/synus/bin/alert.sh` that posts to Telegram; see `telegram-or-discord-bot`).

## 4. Schedule it
systemd user timer:
```ini
# ~/.config/systemd/user/<slug>-<job>.service
[Unit]
Description=<slug> <job>
[Service]
Type=oneshot
WorkingDirectory=%h/synus/projects/<slug>
Environment=SYNUS_ALERT_CMD=%h/synus/bin/alert.sh
ExecStart=%h/synus/bin/run_job.sh <slug>-<job> 1800 %h/synus/projects/<slug>/jobs/<job>.sh

# ~/.config/systemd/user/<slug>-<job>.timer
[Unit]
Description=<slug> <job> schedule
[Timer]
OnCalendar=Mon..Fri *-*-* 08:00:00 Europe/Berlin
Persistent=true
RandomizedDelaySec=120
[Install]
WantedBy=timers.target
```
```bash
systemd-analyze calendar 'Mon..Fri *-*-* 08:00:00 Europe/Berlin'   # shows next trigger
systemctl --user daemon-reload && systemctl --user enable --now <slug>-<job>.timer
systemctl --user list-timers | grep <slug>
systemctl --user start <slug>-<job>.service && journalctl --user -u <slug>-<job> -n 20 --no-pager
```
Run `loginctl enable-linger synus` once (may need sudo; ask) so timers fire without a login session.

cron alternative (`crontab -e`). Ubuntu's cron ignores `CRON_TZ` and uses the server timezone, so convert the user's time to server time (or prefer the systemd timer above, which takes a timezone):
```
7 8 * * 1-5 /home/synus/synus/bin/run_job.sh <slug>-<job> 1800 /home/synus/synus/projects/<slug>/jobs/<job>.sh
```
Stagger minutes (`7` not `0`) so heavy jobs do not pile up on the hour.

Agent scheduler jobs: the prompt states the goal, file paths, done criteria, where output goes, who to notify, and what to report if a step fails. Dangerous commands are denied in unattended runs, so design around them.

## 5. Alerts and observability
- Failure alert on non-zero exit or timeout, with job name, reason and the last log lines. Never log secrets, so the tail is safe to send.
- Dead-man check: a job that silently stops is worse than one that fails. Add a daily check (or use the `monitoring` skill) that alerts if `~/synus/logs/<name>.last` is older than 2x the interval: `find ~/synus/logs -name '<name>.last' -mmin +2880`.
- Alert once per incident, not every run (the wrapper does this unless `ALERT_EVERY_FAIL=1`); send a "recovered" note if useful.
- Keep logs bounded (the wrapper trims at ~5 MB).

## Quality bar / done
- Ran manually twice in a row: the second run is a no-op or gives an identical result.
- Overlap test: two runs started together, the second logs "skipped".
- Forced failure (bad URL, `exit 1`) produces exactly one alert and a `fail` heartbeat.
- Next run time shown to the user in their timezone (`list-timers` or the scheduler list).
- NOTES.md records schedule, unit names, log path, and how to pause: `systemctl --user disable --now <slug>-<job>.timer`.

## Pitfalls
- DST: jobs between 02:00 and 03:00 may skip or double. Use a timezone in `OnCalendar` and avoid that window.
- `%` in crontab lines must be escaped as `\%`.
- `uv`, `node` etc. live in `~/.local/bin` or nvm paths that cron does not see; use absolute paths.
- Jobs that send messages need idempotency most: record sent IDs so a retry never double-sends.

## Safety
- Ask before scheduling anything that spends money, sends messages, emails or posts to other people, deletes data, or hits third-party sites heavily.
- Never put secrets in crontab, unit files, job prompts or logs; reference vault labels.
- Give the user a one-line way to pause every job you create.
