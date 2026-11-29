#!/usr/bin/env bash
set -euo pipefail

root=$1
manifest="$root/assets/release-manifest.json"
(cd "$root/assets" && sha256sum --check --strict SHA256SUMS.txt)
for kind in server scanner; do
  repository=$(jq -er --arg kind "$kind" '.images[$kind].repository' "$manifest")
  digest=$(jq -er --arg kind "$kind" '.images[$kind].digest' "$manifest")
  tag="$repository:$VERSION"
  oras cp --from-oci-layout "$root/$kind/image.tar@$digest" "$tag"
  test "$(oras manifest fetch --descriptor "$tag" | jq -er .digest)" = "$digest"
done

chart=$(jq -er .chart.reference "$manifest")
digest=$(jq -er .chart.digest "$manifest")
archive=$(jq -er .chart.file "$manifest")
tag="${chart#oci://}:$VERSION"
oras cp --from-oci-layout "$root/chart/chart.tar@$digest" "$tag"
test "$(oras manifest fetch --descriptor "$tag" | jq -er .digest)" = "$digest"
mkdir -p "$root/chart-readback"
helm pull "$chart" --version "$VERSION" --destination "$root/chart-readback"
cmp "$root/assets/$archive" "$root/chart-readback/$archive"
