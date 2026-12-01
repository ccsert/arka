#!/usr/bin/env bash
set -euo pipefail

directory=$1
mkdir -p "$directory"
archive="$directory/ohpm.zip"
curl --fail --silent --show-error --location --retry 3 --max-time 180 \
  https://repo.huaweicloud.com/openharmony/ohpm/5.0.2/oh-command-line-tools-20240715.zip \
  -o "$archive"
printf 'a91888b3c1623d29fd0e387eee4f5e9523cc8f6242de9cb4be3ef8c46eab7e4a  %s\n' "$archive" | shasum -a 256 -c - >&2
unzip -oq "$archive" 'oh-command-line-tools/ohpm/*' -d "$directory"
tool="$directory/oh-command-line-tools/ohpm"
test -f "$tool/bin/pm-cli.js"
rm "$archive"
printf 'ARKA_MATRIX_OHPM_HOME=%s\n' "$tool" >>"$GITHUB_ENV"
