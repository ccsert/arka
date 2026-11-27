#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

postgres_address="$(docker compose port postgres 5432)"
export ARKA_BACKUP_DRILL_DATABASE_URL="postgres://arka:arka-dev-password@127.0.0.1:${postgres_address##*:}/postgres?sslmode=disable"
export ARKA_TEST_S3_ENDPOINT="${ARKA_TEST_S3_ENDPOINT:-http://127.0.0.1:9000}"

drill_dir="$(mktemp -d)"
export ARKA_BACKUP_DRILL_BLOB_FILE="$drill_dir/fixture.blob"
source_db=arka_backup_drill_source
restored_db=arka_backup_drill
source_created=false
restored_created=false

pg() {
  docker compose exec -T postgres "$@"
}

drill_stage() {
  ARKA_BACKUP_DRILL_STAGE="$1" go test -count=1 -v ./internal/e2e -run '^TestV10BackupDrill$'
}

cleanup() {
  local outcome=$?
  trap - EXIT
  if [[ -f "$ARKA_BACKUP_DRILL_BLOB_FILE" ]]; then
    drill_stage cleanup || outcome=1
  fi
  if "$restored_created"; then
    pg dropdb -U arka --if-exists "$restored_db" || outcome=1
  fi
  if "$source_created"; then
    pg dropdb -U arka --if-exists "$source_db" || outcome=1
  fi
  rm -rf "$drill_dir" || outcome=1
  if [[ "$outcome" -eq 0 ]]; then
    echo 'Cleanup complete: scratch databases, temporary archives, and fixture objects removed.'
  fi
  exit "$outcome"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# A pre-existing database with either name is left untouched.
pg createdb -U arka "$restored_db"
restored_created=true
pg createdb -U arka "$source_db"
source_created=true
drill_stage seed

manifest() {
  pg psql -X -qAt -v ON_ERROR_STOP=1 -U arka -d "$1" -c "
    SELECT 'migrations=' || count(*) FROM schema_migrations
    UNION ALL SELECT 'repositories=' || count(*) FROM repositories
    UNION ALL SELECT 'storage_pools=' || count(*) FROM storage_pools
    UNION ALL SELECT 'assets=' || count(*) FROM assets
    UNION ALL SELECT 'blobs=' || count(*) FROM blobs
    UNION ALL SELECT 'asset=' || repo_id || '/' || path || ' ' || sha256 || ' ' || size_bytes FROM assets
    ORDER BY 1"
}

manifest "$source_db" > "$drill_dir/source.manifest"
pg pg_dump -U arka --format=custom "$source_db" > "$drill_dir/database.dump"
pg pg_restore -U arka --no-owner --no-privileges --single-transaction -d "$restored_db" < "$drill_dir/database.dump"
manifest "$restored_db" > "$drill_dir/restored.manifest"
diff -u "$drill_dir/source.manifest" "$drill_dir/restored.manifest"
echo "PostgreSQL restore matches the source manifest ($(wc -c < "$drill_dir/database.dump" | tr -d ' ') archive bytes)."
cat "$drill_dir/restored.manifest"

drill_stage restore
echo 'Backup/restore checksum drill passed.'
