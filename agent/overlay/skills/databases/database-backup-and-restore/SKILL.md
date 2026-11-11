---
name: database-backup-and-restore
description: "Back up PostgreSQL/MySQL/SQLite on a schedule with checksums, retention and off-site copies, and prove restores work. Use for any DB."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [databases, backup, restore, postgres, pg_dump, mysql, sqlite, disaster-recovery, restic]
    related_skills: [backups, migration-planning, postgres-schema-design, scheduled-job-design, monitoring]
---

# Database backup and restore

Use when a project has a database that matters, before any risky change (migration, upgrade, bulk delete), when the user asks "are we backed up?", or when data must be recovered. A backup that has never been restored is not a backup. For file/directory backups in general see `backups`; this skill covers the database-specific parts.

## 1. Inputs to ask for
- Which databases (engine, version, host, size: `SELECT pg_size_pretty(pg_database_size(current_database()));`) and where they run (local service, docker container, managed service).
- Recovery goals: how much data loss is acceptable (RPO: e.g. 24 h, 1 h, minutes) and how fast it must be back (RTO).
- Retention (e.g. 14 daily, 8 weekly, 6 monthly) and off-site target, if any (another server, S3-compatible bucket, Backblaze B2). Off-site storage may cost money: ask.
- Connection as a vault label (SYNUS.md section 5); ideally a dedicated read-only backup role.
- For a restore: which backup/point in time, and restore to a new DB (default) or over the existing one (needs explicit approval).

## 2. Setup
```bash
command -v pg_dump pg_restore psql mysqldump sqlite3 restic age
# Client version must be >= server major version:
pg_dump --version; psql -XAtc 'show server_version'
# Missing tools (system packages: ask first): sudo apt install postgresql-client-16 sqlite3 restic age
# Container DBs: docker exec <ctr> pg_dump ... (no host client needed)
mkdir -p ~/synus/backups/<slug> && chmod 700 ~/synus/backups ~/synus/backups/<slug>
```
Credentials: put `host:port:db:user:password` in `~/.pgpass` (chmod 600) written by a small script that reads the vault entry, or run with `synus-secrets run <label> -- ...` exporting `PGPASSWORD`. Never on the command line. Backup role: `CREATE ROLE app_backup LOGIN; GRANT pg_read_all_data TO app_backup;` (Postgres 14+).

## 3. Procedure
1. Logical backup (default for DBs up to tens of GB):
   ```bash
   python3 <skill_dir>/scripts/pg_backup.py backup \
     --dsn "host=127.0.0.1 port=5432 dbname=<db> user=app_backup" --out ~/synus/backups/<slug> --keep 14
   (umask 077; pg_dumpall --globals-only --no-role-passwords > ~/synus/backups/<slug>/globals.sql)   # roles, needs superuser
   ```
   The script runs `pg_dump -Fc`, writes atomically, stores a `.sha256`, checks the archive with `pg_restore --list`, and prunes old dumps. Equivalent manual command: `pg_dump -Fc --no-password -f <file>.dump "<dsn>"`.
   - MySQL/MariaDB: `mysqldump --single-transaction --routines --triggers --defaults-extra-file=~/.my.cnf <db> | gzip > <file>.sql.gz` (password in the 0600 `~/.my.cnf`, not argv).
   - SQLite: `sqlite3 app.db ".backup '<file>.sqlite'"` (safe while the app runs; never just `cp` a live WAL database), then `sqlite3 <file>.sqlite 'PRAGMA integrity_check'`.
2. Point-in-time recovery (when RPO is under a day or DB is large): physical base backups with WAL archiving, using `pg_basebackup` plus `archive_command`, or pgBackRest (apt `pgbackrest`, free). Needs server config changes and a restart: ask first and document it.
3. Schedule with the built-in scheduler (SYNUS.md section 3; see `scheduled-job-design`). Self-contained job prompt: run the backup command, verify, report size and duration, alert the user on failure. Typical: daily at a quiet hour, plus before every migration.
4. Off-site copy (3-2-1 rule) if the user agreed: encrypt before it leaves the server.
   ```bash
   restic -r <repo> backup ~/synus/backups/<slug>        # RESTIC_PASSWORD / repo keys from the vault via env
   restic -r <repo> forget --keep-daily 14 --keep-weekly 8 --keep-monthly 6 --prune
   # or: age -r <recipient-pubkey> -o file.dump.age file.dump, then rclone copy
   ```
5. Restore test, at least monthly as a scheduled job and always before relying on backups for a risky change:
   ```bash
   python3 <skill_dir>/scripts/pg_backup.py restore-test ~/synus/backups/<slug>/<file>.dump \
     --dsn "host=127.0.0.1 port=5433 dbname=postgres user=postgres" --check-table public.<important_table>
   ```
   Use a scratch Postgres (e.g. `docker run -d --rm --name restore-test -p 127.0.0.1:5433:5432 -e POSTGRES_PASSWORD_FILE=... postgres:16`) so tests never touch production. Compare row counts of key tables with production.
6. Real restore (incident): stop or pause writers; restore into a NEW database (`createdb <db>_restored && pg_restore --no-owner -j4 -d <db>_restored <file>.dump`); validate with the user; then switch the app's connection or rename databases during a short window. Restoring over the live DB (`pg_restore --clean`) only with explicit approval and after dumping the current state first.
7. Partial restore: `pg_restore -l file.dump > toc.txt`, edit the list, `pg_restore -L toc.txt ...`, or `-t <table>` into a scratch DB and copy rows across.
8. Record in NOTES.md: what is backed up, where, schedule, retention, last successful restore test (date + result), and the restore runbook command lines (without secrets).

## 4. Definition of done
- Scheduled backup job exists and has succeeded at least once; files are mode 600 in a 700 directory.
- A restore test from the latest backup passed, with row counts of key tables shown.
- Retention prunes old copies; off-site copy encrypted (if agreed); disk headroom checked (`df -h`, dump size x retention).
- Failure of the job notifies the user; runbook written in NOTES.md.

## 5. Pitfalls
- `pg_dump` older than the server fails or produces incomplete dumps; match the major version (use the server's docker image if needed).
- Plain SQL dumps cannot be restored in parallel or selectively; prefer `-Fc` (or `-Fd -j N` for big DBs).
- `pg_dump` skips roles and tablespaces; keep `globals.sql` too.
- Backups on the same disk as the database do not survive disk loss or a lost VPS.
- Copying the Postgres data directory of a running server gives a corrupt backup.
- Restoring with roles that do not exist: use `--no-owner --no-privileges` or recreate roles from globals first.
- Silent failures: a cron job that writes 0-byte files for weeks. Always check size and `pg_restore --list`.

## 6. Safety
- Dumps contain all the data, often personal or financial: keep them 0600, never in a git repo, a public web directory or an unencrypted third-party bucket.
- Never print DB or restic/age passwords; keep them in the vault and pass through the environment or 0600 files. If one leaks into a log, say so and ask the user to rotate it.
- Ask before: restoring over an existing database, dropping any database other than a scratch `*restore_test*` one, changing server config (WAL archiving), installing system packages, or paid off-site storage.
- Deleting old backups beyond the agreed retention is irreversible: ask first.
- This is operational guidance; for regulated data (health, payments) the user's compliance requirements may demand more (encryption keys, retention law). Not legal advice.
