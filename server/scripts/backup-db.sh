#!/bin/bash
set -euo pipefail

# ============================================================
#  TRIMS: PostgreSQL backup (run via cron/systemd timer)
#  Usage: ./scripts/backup-db.sh [restore <dump-file>]
#
#  Env:
#    DATABASE_URL     postgres connection string (required)
#    BACKUP_DIR       where dumps are written (default ./backups)
#    BACKUP_RETENTION days to keep dumps (default 14)
# ============================================================

BACKUP_DIR="${BACKUP_DIR:-./backups}"
RETENTION="${BACKUP_RETENTION:-14}"
DB_URL="${DATABASE_URL:-}"

# A dump is the whole customer database. Without this the directory and every
# dump were created with the default umask (world-readable), and the default
# ./backups sits inside the repo where `git add -A` would pick it up.
umask 077

[ -z "$DB_URL" ] && { echo "ERROR: DATABASE_URL is required"; exit 1; }
command -v pg_dump >/dev/null 2>&1 || { echo "ERROR: pg_dump not found (install postgresql-client)"; exit 1; }

if [ "${1:-}" = "restore" ]; then
    DUMP="${2:-}"
    [ -f "$DUMP" ] || { echo "ERROR: dump file '$DUMP' not found"; exit 1; }
    pg_restore --list "$DUMP" >/dev/null || { echo "ERROR: '$DUMP' is not a readable pg_dump archive"; exit 1; }
    # --clean drops every object in the target first, so the operator confirms
    # the target and the target is dumped before anything is dropped. A mistyped
    # command or the wrong DATABASE_URL must not wipe a database for good.
    TARGET=$(printf '%s' "$DB_URL" | sed -E 's#^([A-Za-z]+://)[^@/]*@#\1#; s#\?.*$##; s#password=[^ ]*#password=***#')
    if [ "${RESTORE_CONFIRM:-}" != "yes" ]; then
        [ -t 0 ] || { echo "ERROR: restore is destructive; set RESTORE_CONFIRM=yes to run it without a terminal"; exit 1; }
        printf 'Restore %s over %s? Every object in it is dropped first.\nType "restore" to continue: ' "$DUMP" "$TARGET"
        read -r answer
        [ "$answer" = "restore" ] || { echo "Aborted."; exit 1; }
    fi
    mkdir -p "$BACKUP_DIR"
    [ -f "$BACKUP_DIR/.gitignore" ] || printf '*\n' > "$BACKUP_DIR/.gitignore"
    SAFETY="$BACKUP_DIR/trims-pre-restore-$(date -u +%Y%m%dT%H%M%SZ).dump"
    echo "Saving the current state of $TARGET to $SAFETY ..."
    pg_dump --no-owner --format=custom --file "$SAFETY" "$DB_URL"
    echo "Restoring $DUMP into $TARGET ..."
    pg_restore --clean --if-exists --no-owner --dbname "$DB_URL" "$DUMP"
    echo "Restore complete. The previous state is in $SAFETY."
    exit 0
fi

mkdir -p "$BACKUP_DIR"
# Keep dumps out of git even when BACKUP_DIR is inside a checkout.
[ -f "$BACKUP_DIR/.gitignore" ] || printf '*\n' > "$BACKUP_DIR/.gitignore"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$BACKUP_DIR/trims-$STAMP.dump"

echo "Backing up to $OUT ..."
# Custom format (-Fc) -> compressed + supports selective/parallel restore.
pg_dump --no-owner --format=custom --file "$OUT" "$DB_URL"
echo "Backup complete: $OUT"

# Prune old dumps.
find "$BACKUP_DIR" -name 'trims-*.dump' -type f -mtime +"$RETENTION" -delete 2>/dev/null || true
echo "Pruned dumps older than ${RETENTION} days."
