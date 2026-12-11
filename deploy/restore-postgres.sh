#!/usr/bin/env sh
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 backups/postgres/file.sql.gz" >&2
  exit 1
fi

BACKUP=$1
if [ ! -f "$BACKUP" ]; then
  echo "backup file not found: $BACKUP" >&2
  exit 1
fi

gzip -dc "$BACKUP" | docker compose exec -T postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1'
