#!/bin/sh
set -eu
export LC_ALL=C

mount=${DB_MOUNT:-/var/lib/grype}
releases="$mount/${DB_STAGING_DIR:-releases}"
current="$mount/${DB_CURRENT_LINK:-current}"
keep=${DB_KEEP_RELEASES:-2}

fail() {
    printf 'Grype database rotation failed: %s\n' "$*" >&2
    exit 1
}

mkdir -p "$releases"
[ ! -L "$releases" ] || fail "$releases must be a directory on the database volume"
previous=$(readlink "$current" || true)
if [ -z "$previous" ] && [ -e "$current" ]; then
    fail "$current must be a symlink"
fi

# Stage in a new cache on the same filesystem. Grype may replace files inside it.
stage=$(mktemp -d "$releases/$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")
release=${stage##*/}
target="${releases##*/}/$release"
pending="$current.tmp.$release"
cleanup() {
    rm -f "$pending"
    # Also protect the new release if a signal arrived immediately after rename.
    if [ "$(readlink "$current" || true)" != "$target" ]; then
        rm -rf "$stage"
    fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

export GRYPE_DB_CACHE_DIR="$stage" GRYPE_DB_VALIDATE_AGE=true
export GRYPE_DB_VALIDATE_BY_HASH_ON_START=true GRYPE_CHECK_FOR_APP_UPDATE=false
export GRYPE_DB_REQUIRE_UPDATE_CHECK=true
export GRYPE_DB_MAX_ALLOWED_BUILT_AGE="${DB_MAX_AGE_HOURS:-96}h"
if [ -n "${DB_ARCHIVE_URL:-}" ]; then
    grype db import -- "$DB_ARCHIVE_URL" || fail 'archive import failed'
else
    grype db update || fail 'database update failed'
fi
grype db status || fail 'invalid database schema, integrity or build age'
set -- "$stage"/*/vulnerability.db
[ "$#" -eq 1 ] && [ -f "$1" ] && [ -s "$1" ] && [ ! -L "$1" ] && [ ! -L "${1%/*}" ] ||
    fail 'missing or empty vulnerability.db, or database path is a symlink'

# Rename the new relative symlink over the old one without traversing its target.
ln -s "$target" "$pending"
case $(uname -s) in
    Darwin) mv -fh "$pending" "$current" ;;
    *) mv -Tf "$pending" "$current" ;;
esac
printf 'Activated Grype database %s\n' "$target"

# Keep the active release and the one that was active before the switch. Only
# prune paths with names created by this updater, newest first in UTC order.
remaining=$((keep - 1))
if [ -n "$previous" ]; then
    remaining=$((remaining - 1))
fi
prune() {
    while [ "$#" -gt 0 ]; do
        candidate=$1
        shift
        [ -d "$candidate" ] && [ ! -L "$candidate" ] || continue
        relative="${releases##*/}/${candidate##*/}"
        [ "$relative" != "$target" ] && [ "$relative" != "$previous" ] || continue
        if [ "$remaining" -gt 0 ]; then
            remaining=$((remaining - 1))
        else
            rm -rf "$candidate"
        fi
    done
}
set --
for candidate in "$releases"/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z-??????; do
    set -- "$candidate" "$@"
done
prune "$@"
