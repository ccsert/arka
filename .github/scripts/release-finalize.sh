#!/usr/bin/env bash
set -euo pipefail

bash .github/scripts/release-check-tag.sh
gh release view "$TAG" --json isDraft,isPrerelease |
  jq -e --argjson prerelease "$IS_PRERELEASE" '.isDraft and .isPrerelease == $prerelease' >/dev/null
readback=$(mktemp -d)
trap 'rm -rf "$readback"' EXIT
gh release view "$TAG" --json body |
  jq -erj '.body | gsub("\\r\\n"; "\n") | sub("\\n+$"; "")' > "$readback/release-body"
notes_sha256=$(sha256sum "$readback/release-body" | cut -d ' ' -f 1)
if [[ $notes_sha256 != "$NOTES_SHA256" ]]; then
  printf 'Release notes changed after draft verification; refusing to publish.\n' >&2
  exit 1
fi
gh release download "$TAG" --pattern release-manifest.json --dir "$readback"
manifest="$readback/release-manifest.json"
printf '%s  %s\n' "$MANIFEST_SHA256" "$manifest" | sha256sum --check --strict

for kind in server scanner; do
  repository=$(jq -er --arg kind "$kind" '.images[$kind].repository' "$manifest")
  digest=$(jq -er --arg kind "$kind" '.images[$kind].digest' "$manifest")
  test "$(oras manifest fetch --descriptor "$repository:$VERSION" | jq -er .digest)" = "$digest"
done
chart=$(jq -er .chart.reference "$manifest")
digest=$(jq -er .chart.digest "$manifest")
test "$(oras manifest fetch --descriptor "${chart#oci://}:$VERSION" | jq -er .digest)" = "$digest"

latest=false
if [[ $IS_PRERELEASE == false ]]; then
  # A queued backfill may finish after a newer stable tag. Keep both latest aliases monotonic.
  newest=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" |
    jq -r '.[] | select(.draft == false and .prerelease == false) | .tag_name |
      select(test("^v[0-9]+\\.[0-9]+\\.[0-9]+$"))' | sort -V | tail -n 1)
  if [[ -z $newest || $(printf '%s\n%s\n' "$newest" "$TAG" | sort -V | tail -n 1) == "$TAG" ]]; then
    for kind in server scanner; do
      repository=$(jq -er --arg kind "$kind" '.images[$kind].repository' "$manifest")
      digest=$(jq -er --arg kind "$kind" '.images[$kind].digest' "$manifest")
      oras tag "$repository@$digest" latest
      test "$(oras manifest fetch --descriptor "$repository:latest" | jq -er .digest)" = "$digest"
    done
    latest=true
  fi
fi

gh release edit "$TAG" --verify-tag --draft=false --prerelease="$IS_PRERELEASE" --latest="$latest"
