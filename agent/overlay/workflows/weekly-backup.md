# Workflow: weekly backup

**Purpose:** keep restorable copies of projects and data, on and off the VPS, and prove they work.
**Skills:** backups, monitoring.
**Trigger:** scheduled weekly (e.g. `0 3 * * 0`). The backup itself is a plain script; the agent runs and checks it.

## Inputs
Source dirs, databases (SQLite paths, Postgres/docker service), retention (default 14 days local, 8 weekly off-box), off-box destination approved by the user (rclone remote or restic repo; credentials by vault label).

## Steps
1. Preflight: free disk (`df -h`), enough for the archive; list what will be included.
2. Run `~/synus/bin/backup.sh` (from the backups skill) with `SRC`, `DEST`, `SQLITE_DBS`, `PG_URL` set from config. Confirm exit 0 and the `.sha256`.
3. Copy off-box (`rclone copy` or `restic backup`); verify the remote listing shows the new file and its size.
4. Restore test: extract to `/tmp/restore-test`, verify checksum, `PRAGMA integrity_check` on SQLite copies, list key files; remove the temp dir.
5. Prune per retention (the script handles local; prune remote only per approved policy).
6. Log to `~/synus/logs/backup.log`.

## Job prompt
"Run the weekly backup per overlay/workflows/weekly-backup.md. Report one line on success: size, local path, off-box result, restore test result. On any failure, say which step failed, the error, and what you need. Never delete backups outside the retention policy. Never print secrets."

## Quality bar
Restore test passes every run; backup size trend sanity (alert if it drops over 50% or is zero); failures reported the same day; at least one copy off the VPS.

## Report
One line on success; detailed on failure.
