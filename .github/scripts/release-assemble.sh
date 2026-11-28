#!/usr/bin/env bash
set -euo pipefail

root=$1
(
  cd "$root/assets"
  sha256sum --check --strict archive-checksums.txt
  rm archive-checksums.txt
)
jq -n --arg tag "$TAG" --arg version "$VERSION" --arg commit "$COMMIT" --arg created "$CREATED" \
  --argjson prerelease "$IS_PRERELEASE" --slurpfile server "$root/server/oci.json" \
  --slurpfile scanner "$root/scanner/oci.json" --slurpfile chart "$root/chart/chart.json" '
  {
    schemaVersion: 1, tag: $tag, version: $version, commit: $commit, created: $created,
    prerelease: $prerelease, images: {server: $server[0], scanner: $scanner[0]}, chart: $chart[0],
    serverImageDigest: $server[0].digest, scannerImageDigest: $scanner[0].digest,
    chartOciRef: ($chart[0].reference + ":" + $version)
  }
' > "$root/assets/release-manifest.json"
mv "$root/chart/arka-$VERSION.tgz" "$root/assets/"
cd "$root/assets"
assets=()
for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
  assets+=("arka-$TAG-$target.tar.gz" "arkactl-$TAG-$target.tar.gz")
done
assets+=("arkactl-$TAG-windows-amd64.zip" "arka-$VERSION.tgz" release-manifest.json)
sha256sum "${assets[@]}" > SHA256SUMS.txt
sha256sum --check --strict SHA256SUMS.txt
