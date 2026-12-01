#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/cli-matrix-formats.sh
source "$script_dir/cli-matrix-formats.sh"

# Read NUL-delimited git paths on stdin, including old paths for renames (git diff --no-renames).
selected=,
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
    scripts/cli-matrix*|.github/workflows/cli-matrix.yml|Dockerfile|docker-compose.quickstart.yml|go.mod|go.sum)
      selected=",$core,$wave2,$wave3," ;;
  esac
done

rows=()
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
