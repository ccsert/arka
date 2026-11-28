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
  for kind in server scanner; do
    jq -r --arg kind "$kind" --arg version "$VERSION" '
      .images[$kind] | "- `\(.repository):\($version)` (`\(.repository)@\(.digest)`)"
    ' "$manifest"
  done
  jq -r --arg version "$VERSION" '
    .chart | "- Helm `\(.reference)` (version `\($version)`, digest `\(.digest)`)"
  ' "$manifest"
  printf '\nThe server archives include arka, arkactl, the Console and BUILDINFO. Standalone arkactl archives are also available.\n'
  printf '\nDownload the required assets, SHA256SUMS.txt and SHA256SUMS.txt.bundle. Use Cosign to verify the checksum manifest.\n\n'
  printf '    cosign verify-blob --bundle SHA256SUMS.txt.bundle \\\n'
  printf '      --certificate-oidc-issuer https://token.actions.githubusercontent.com \\\n'
  printf '      --certificate-identity "%s" SHA256SUMS.txt\n' "$CERTIFICATE_IDENTITY"
  printf '\nVerify the downloaded files with sha256sum or shasum on macOS.\n\n'
  printf '    sha256sum --check --ignore-missing SHA256SUMS.txt\n'
  printf '    shasum -a 256 -c --ignore-missing SHA256SUMS.txt\n'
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
