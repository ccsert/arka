#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/cli-matrix-formats.sh
source "$script_dir/cli-matrix-formats.sh"

select_shards() {
  local selected=, path format wave formats
  local -a rows=() candidates
  while IFS= read -rd '' path; do
    case $path in
      internal/formats/*/*|docs/zh-CN/guides/*|docs/guides/*)
        format=${path#internal/formats/}
        format=${format#docs/zh-CN/guides/}
        format=${format#docs/guides/}
        format=${format%%/*}
        format=${format%.md}
        [[ $format != golang ]] || format=go
        selected+="$format," ;;
      internal/core/*|internal/spi/*|internal/protocol/*|internal/httpapi/*|internal/auth/*|\
      internal/storage/*|internal/store/postgres/*|internal/security/*|internal/config/*|internal/domain/*|\
      internal/observability/*|internal/events/*|internal/signing/*|internal/jobs/*|internal/retention/*|\
      internal/webhooks/*|internal/compat/*|pkg/*|cmd/arka/*|cmd/arkactl/*|\
      scripts/cli-matrix*|.github/workflows/cli-matrix.yml|Dockerfile|\
      docker-compose.quickstart.yml|go.mod|go.sum)
        selected=",$core,$wave2,$wave3," ;;
    esac
  done

  for wave in core wave2 wave3; do
    IFS=, read -ra candidates <<<"${!wave}"
    formats=''
    for format in "${candidates[@]}"; do
      if [[ $selected == *",$format,"* ]]; then formats+="${formats:+,}$format"; fi
    done
    if [[ $formats ]]; then
      rows+=("{\"wave\":\"$wave\",\"formats\":\"$formats\"}")
    fi
  done
  (IFS=,; printf '{"include":[%s]}\n' "${rows[*]-}")
}

case $# in
  0) select_shards ;; # Read NUL-delimited paths from stdin.
  2)
    if [[ ! $1 || ! $2 ]]; then
      printf 'Both BASE_SHA and HEAD_SHA are required\n' >&2
      exit 2
    fi
    # Treat renames as a deletion and addition so both paths select their shards.
    shards=$(git diff --name-only -z --no-renames "$1...$2" -- | select_shards)
    printf '%s\n' "$shards" ;;
  *) printf 'Usage: %s [BASE_SHA HEAD_SHA]\n' "$0" >&2; exit 2 ;;
esac
