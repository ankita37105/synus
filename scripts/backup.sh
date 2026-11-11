#!/bin/sh
# Consistent online backup of control.db and every per-user vault using
# sqlite3 ".backup" (safe while the engine is running, WAL-aware).
# Usage: scripts/backup.sh [dest_dir]
# Env:   SYNUS_DATA_DIR (default ./.dev-data), SYNUS_BACKUP_KEEP (default 7)
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
DATA="${SYNUS_DATA_DIR:-$ROOT/.dev-data}"
DEST_ROOT="${1:-${SYNUS_BACKUP_DIR:-$ROOT/backups}}"
KEEP="${SYNUS_BACKUP_KEEP:-7}"

command -v sqlite3 >/dev/null 2>&1 || { echo "backup.sh: sqlite3 not found" >&2; exit 1; }
[ -f "$DATA/control.db" ] || { echo "backup.sh: $DATA/control.db not found" >&2; exit 1; }

stamp=$(date -u +%Y%m%dT%H%M%SZ)
dest="$DEST_ROOT/$stamp"
mkdir -p "$dest/vaults"

sqlite3 "$DATA/control.db" ".backup '$dest/control.db'"
echo "backed up control.db"

n=0
if [ -d "$DATA/vaults" ]; then
  # Vaults may sit directly in vaults/ or in per-user subdirectories.
  find "$DATA/vaults" -type f -name '*.db' | while IFS= read -r f; do
    rel=${f#"$DATA/vaults/"}
    mkdir -p "$dest/vaults/$(dirname -- "$rel")"
    sqlite3 "$f" ".backup '$dest/vaults/$rel'"
  done
  n=$(find "$dest/vaults" -type f -name '*.db' | wc -l | tr -d ' ')
fi
echo "backed up $n vault(s)"

tar -C "$DEST_ROOT" -czf "$DEST_ROOT/synus-$stamp.tar.gz" "$stamp"
rm -rf "$dest"
echo "wrote $DEST_ROOT/synus-$stamp.tar.gz"

# Prune old archives, keeping the newest $KEEP.
ls -1t "$DEST_ROOT"/synus-*.tar.gz 2>/dev/null | tail -n +"$((KEEP + 1))" | while IFS= read -r old; do
  rm -f -- "$old"
done
