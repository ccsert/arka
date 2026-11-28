#!/usr/bin/env bash
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
rotate="$repo_root/deploy/helm/arka/files/scanner-db-rotate.sh"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/bin" "$scratch/volume"
export DB_MOUNT="$scratch/volume" PATH="$scratch/bin:$PATH"

cat > "$scratch/bin/grype" <<'GRYPE'
#!/bin/sh
set -eu
[ "$1" = db ]
[ "$(readlink "$DB_MOUNT/current" || true)" = "$EXPECTED_CURRENT" ]
case "$GRYPE_DB_CACHE_DIR" in
    "$DB_MOUNT"/releases/*) ;;
    *) exit 91 ;;
esac
[ "$GRYPE_DB_VALIDATE_AGE" = true ]
[ "$GRYPE_DB_VALIDATE_BY_HASH_ON_START" = true ]
[ "$GRYPE_DB_MAX_ALLOWED_BUILT_AGE" = 96h ]

case "$2" in
    update|import)
        if [ "$2" = import ]; then
            [ "$3" = -- ] && [ "$4" = "$DB_ARCHIVE_URL" ]
        else
            [ -z "${DB_ARCHIVE_URL:-}" ]
        fi
        mkdir -p "$GRYPE_DB_CACHE_DIR/6"
        if [ "$FIXTURE" = empty ]; then
            touch "$GRYPE_DB_CACHE_DIR/6/vulnerability.db"
        else
            printf '%s\n' "$FIXTURE" > "$GRYPE_DB_CACHE_DIR/6/vulnerability.db"
        fi
        [ "$FIXTURE" != failed-download ]
        ;;
    status)
        [ "$FIXTURE" != corrupt ] && [ "$FIXTURE" != stale ]
        ;;
    *) exit 92 ;;
esac
GRYPE
# The mock verifies the staging environment supplied by the rotation script.
chmod +x "$scratch/bin/grype"

export EXPECTED_CURRENT=
FIXTURE=r1 sh "$rotate"
r1=$(readlink "$DB_MOUNT/current")
[[ $r1 == releases/* && $(cat "$DB_MOUNT/current/6/vulnerability.db") == r1 ]]
printf 'PASS: cold start activates r1 through a relative symlink\n'

export EXPECTED_CURRENT=$r1
for failure in failed-download corrupt stale empty; do
    if FIXTURE=$failure sh "$rotate" > "$scratch/failure.log" 2>&1; then
        printf 'Rotation accepted %s\n' "$failure" >&2
        exit 1
    fi
    grep -q 'Grype database rotation failed:' "$scratch/failure.log"
    [[ $(readlink "$DB_MOUNT/current") == "$r1" ]]
    [[ $(cat "$DB_MOUNT/current/6/vulnerability.db") == r1 ]]
    releases=("$DB_MOUNT"/releases/*)
    [[ ${#releases[@]} == 1 && ${releases[0]} == "$DB_MOUNT/$r1" ]]
    [[ -z $(find "$DB_MOUNT" -name 'current.tmp.*' -print) ]]
    printf 'PASS: %s removed from staging; r1 stays active\n' "$failure"
done

exec 3< "$DB_MOUNT/current/6/vulnerability.db"
for release in r2 r3 r4; do
    EXPECTED_CURRENT=$(readlink "$DB_MOUNT/current")
    DB_ARCHIVE_URL=https://mirror.example.invalid/grype-db.tar.gz FIXTURE=$release sh "$rotate"
    [[ $(cat "$DB_MOUNT/current/6/vulnerability.db") == "$release" ]]
done
releases=("$DB_MOUNT"/releases/*)
[[ ${#releases[@]} == 2 && ! -e $DB_MOUNT/$r1 ]]
[[ $(cat "$DB_MOUNT/$EXPECTED_CURRENT/6/vulnerability.db") == r3 ]]
IFS= read -r open_database <&3
exec 3<&-
[[ $open_database == r1 ]]
printf 'PASS: r4 active, r3 retained, r1 pruned and its open file handle still readable\n'
