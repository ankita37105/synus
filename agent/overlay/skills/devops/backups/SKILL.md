---
name: backups
description: "Set up and verify automated backups of project files, databases and configs with retention and a tested restore."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [backup, restore, sqlite, postgres, retention, restic]
    related_skills: [docker-compose-app, monitoring]
---

# Backups

A backup that was never restored is a guess. Always finish with a restore test.

## 1. Inventory what matters
Project dirs (`~/synus/projects`), databases (SQLite files, Postgres/MySQL), uploads, `.env` files, systemd units, Caddyfile, `~/synus/outputs`. Exclude `node_modules`, `.venv`, caches, `~/.synus/secrets` unless the user asks (and then encrypt).

## 2. Script
Use `scripts/backup.sh` in this skill (copy to `~/synus/bin/backup.sh`, `chmod +x`). It makes a timestamped tar.gz, dumps SQLite safely with `.backup`, optionally dumps Postgres, writes a sha256, and prunes to N days.
```bash
SRC="$HOME/synus/projects" DEST="$HOME/synus/backups" KEEP_DAYS=14 ~/synus/bin/backup.sh
```
Databases: SQLite `sqlite3 db.sqlite ".backup 'out.sqlite'"` (never `cp` a live DB); Postgres `pg_dump -Fc`; docker `docker compose exec -T db pg_dump -U postgres app | gzip`.

## 3. Off-box copy (a backup on the same disk is not enough)
Ask the user where: their own S3/B2/Drive/another server. Then `rclone copy ~/synus/backups remote:synus-backups` or `restic -r <repo> backup ~/synus/projects` (restic gives encryption + dedup). Remote credentials come from the Env vault by label; never inline them.

## 4. Schedule
Use the built-in scheduler (see workflow `weekly-backup`) or `systemd --user` timer. Log to `~/synus/logs/backup.log`; the job must exit non-zero on failure and report it.

## 5. Restore test (mandatory)
```bash
mkdir -p /tmp/restore-test && tar -xzf <latest>.tar.gz -C /tmp/restore-test && ls /tmp/restore-test | head
sha256sum -c <latest>.tar.gz.sha256
sqlite3 /tmp/restore-test/<db>.sqlite "PRAGMA integrity_check;"
```
Report: what is covered, schedule, retention, destination, size, last restore test date, and what is NOT covered.
