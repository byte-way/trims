#!/usr/bin/env sh
set -eu

BACKUP_DIR=${BACKUP_DIR:-backups/postgres}
TIMESTAMP=$(date -u +%Y%m%dT%H%M%SZ)
FILE="$BACKUP_DIR/trims-postgres-$TIMESTAMP.sql.gz"

# The dump is the whole customer database: readable by the owner only, and
# kept out of git.
umask 077
mkdir -p "$BACKUP_DIR"
[ -f "$BACKUP_DIR/.gitignore" ] || printf '*\n' > "$BACKUP_DIR/.gitignore"

docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner --no-privileges' | gzip -9 > "$FILE"

echo "$FILE"
