#!/usr/bin/env bash
set -euo pipefail

repo="repos/$GITHUB_REPOSITORY/git"
object=$(gh api "$repo/ref/tags/$TAG" --jq .object)
while [[ $(jq -er .type <<< "$object") == tag ]]; do
  digest=$(jq -er .sha <<< "$object")
  object=$(gh api "$repo/tags/$digest" --jq .object)
done
jq -e --arg commit "$COMMIT" '.type == "commit" and .sha == $commit' <<< "$object" >/dev/null
