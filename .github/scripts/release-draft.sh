#!/usr/bin/env bash
set -euo pipefail

assets=$1
manifest="$assets/release-manifest.json"
flags=(--latest=false)
if [[ $IS_PRERELEASE == true ]]; then
  flags+=(--prerelease)
fi
notes="$RUNNER_TEMP/release-notes.md"
{
  curated_notes="docs/releases/${TAG}.md"
  changelog_body=""
  if [[ -f $curated_notes ]]; then
    cat "$curated_notes"
    printf '\n'
  elif [[ -f CHANGELOG.md ]]; then
    changelog_body=$(awk -v version="$VERSION" '
      BEGIN { prefix = "## [" version "]"; in_section = 0 }
      !in_section && index($0, prefix) == 1 && (length($0) == length(prefix) || substr($0, length(prefix) + 1, 1) == " ") {
        in_section = 1
        next
      }
      in_section && /^## \[/ { exit }
      in_section { lines[++n] = $0 }
      END {
        first = 1
        while (first <= n && lines[first] == "") first++
        last = n
        while (last >= first && lines[last] == "") last--
        for (i = first; i <= last; i++) print lines[i]
      }
    ' CHANGELOG.md)
    printf '# Arka %s\n\n' "$TAG"
    if [[ -n $changelog_body ]]; then
      printf '%s\n\n' "$changelog_body"
      printf 'For full changelog history, see [CHANGELOG.md](%s/%s/blob/%s/CHANGELOG.md).\n' \
        "${GITHUB_SERVER_URL:-https://github.com}" "$GITHUB_REPOSITORY" "$TAG"
    fi
  else
    printf '# Arka %s\n' "$TAG"
  fi
  printf '\n## Downloads and verification\n\n'
  for kind in server scanner; do
    jq -r --arg kind "$kind" --arg version "$VERSION" '
      .images[$kind] | "- `\(.repository):\($version)` (`\(.repository)@\(.digest)`)"
    ' "$manifest"
  done
  jq -r --arg version "$VERSION" '
    .chart | "- Helm `\(.reference)` (version `\($version)`, digest `\(.digest)`)"
  ' "$manifest"
  printf '\nThe server archives include arka, arkactl, the Console and BUILDINFO. Standalone arkactl archives are also available.\n'
  printf '\nFor offline verification, transfer the desired archives, release-manifest.json, SHA256SUMS.txt and SHA256SUMS.txt.bundle. Obtain the matching Sigstore trusted root independently from the public Sigstore TUF repository or a trusted copy of that root. The signed manifest records the SHA-256 of the release copy, sigstore-trusted-root.json.\n\n'
  printf 'Use scripts/verify-release-offline.sh from this source tag with Cosign 3 and jq.\n\n'
  printf '    scripts/verify-release-offline.sh --dir ./release-assets \\\n'
  printf '      --trusted-root /path/to/trusted/sigstore-trusted-root.json \\\n'
  printf "      --identity-regexp '%s' --oidc-issuer '%s'\n" \
    "$(jq -er .certificateIdentityRegexp "$manifest")" "$CERTIFICATE_ISSUER"
  printf "\nThe expected signer is \`%s\`. For an air-gapped image, export it with \`cosign save\` on a connected host and pass the saved directory as \`--image\`. A relocated registry reference contacts that registry.\n" \
    "$CERTIFICATE_IDENTITY"
} > "$notes"

state=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" |
  jq -ers --arg tag "$TAG" '[.[][] | select(.tag_name == $tag)] |
    if length == 0 then "missing" elif length == 1 and .[0].draft then "draft" else "published" end')
case "$state" in
  missing)
    gh release create "$TAG" --verify-tag --draft "${flags[@]}" --title "Arka $TAG" --notes-file "$notes"
    ;;
  draft)
    gh release edit "$TAG" --verify-tag --draft "${flags[@]}" --prerelease="$IS_PRERELEASE" \
      --title "Arka $TAG" --notes-file "$notes"
    ;;
  *)
    printf 'Release %s is already published.\n' "$TAG" >&2
    exit 1
    ;;
esac
gh release upload "$TAG" "$assets"/* --clobber
