#!/usr/bin/env bash
# Timestamped backup with checksum and retention.
# Env: SRC (dir to back up), DEST (backup dir), KEEP_DAYS (default 14),
#      SQLITE_DBS (space-separated sqlite files, optional),
#      PG_URL (optional postgres URL; read from env, never pass on the command line elsewhere)
set -euo pipefail
SRC="${SRC:-$HOME/synus/projects}"
DEST="${DEST:-$HOME/synus/backups}"
KEEP_DAYS="${KEEP_DAYS:-14}"
TS="$(date +%Y%m%d-%H%M%S)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$DEST"

# Consistent SQLite snapshots
for db in ${SQLITE_DBS:-}; do
  [ -f "$db" ] && sqlite3 "$db" ".backup '$WORK/$(basename "$db")'"
done
# Optional Postgres dump
if [ -n "${PG_URL:-}" ]; then
  pg_dump -Fc "$PG_URL" > "$WORK/postgres.dump"
fi

OUT="$DEST/backup-$TS.tar.gz"
tar -czf "$OUT" \
  --exclude='node_modules' --exclude='.venv' --exclude='__pycache__' --exclude='.next' --exclude='.git/objects/pack/*.tmp' \
  -C "$(dirname "$SRC")" "$(basename "$SRC")" \
  -C "$WORK" .
( cd "$DEST" && sha256sum "$(basename "$OUT")" > "$(basename "$OUT").sha256" )

find "$DEST" -name 'backup-*.tar.gz*' -mtime +"$KEEP_DAYS" -delete
echo "OK $OUT $(du -h "$OUT" | cut -f1)"
