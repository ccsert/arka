#!/usr/bin/env bash
set -euo pipefail
# shellcheck source=.github/scripts/release-local-registry.sh
source .github/scripts/release-local-registry.sh

output=$1
stage=$(mktemp -d)
cleanup() {
  stop_registry
  rm -rf "$stage"
}
trap cleanup EXIT
mkdir -p "$output"
cp -R deploy/helm/arka "$stage/arka"

# Current Scanner values use a full reference. The new map uses Chart.appVersion.
python3 - "$stage/arka/values.yaml" "$SERVER_IMAGE" "$SCANNER_IMAGE" "$VERSION" <<'PY'
import sys
from pathlib import Path

import yaml

path, server, scanner, version = sys.argv[1:]
values_file = Path(path)
values = yaml.safe_load(values_file.read_text())
values["image"].update(repository=server, tag="", digest="")
if isinstance(values["scanner"]["image"], dict):
    values["scanner"]["image"].update(repository=scanner, tag="", digest="")
else:
    values["scanner"]["image"] = f"{scanner}:{version}"
values_file.write_text(yaml.safe_dump(values, sort_keys=False))
PY
helm lint "$stage/arka" --strict
helm package "$stage/arka" --version "$VERSION" --app-version "$VERSION" --destination "$output"
chart_archive="$output/arka-$VERSION.tgz"
helm template release-check "$chart_archive" --set scanner.enabled=true \
  --set scanner.dbExistingClaim=release-check > "$stage/rendered.yaml"
python3 - "$stage/rendered.yaml" "$SERVER_IMAGE:$VERSION" "$SCANNER_IMAGE:$VERSION" <<'PY'
import sys
from pathlib import Path

import yaml

path, server, scanner = sys.argv[1:]
docs = yaml.safe_load_all(Path(path).read_text())
images = {
    container["image"]
    for doc in docs if doc and doc["kind"] == "Deployment"
    for container in doc["spec"]["template"]["spec"]["containers"]
}
if images != {server, scanner}:
    sys.exit(f"Unexpected server or Scanner image references: {sorted(images)}")
PY

start_registry
repository="$registry_address/charts/arka"
helm push "$chart_archive" "oci://$registry_address/charts" --plain-http
helm pull "oci://$repository" --plain-http --version "$VERSION" --destination "$stage"
cmp "$chart_archive" "$stage/arka-$VERSION.tgz"
digest=$(oras manifest fetch --plain-http --descriptor "$repository:$VERSION" | jq -er .digest)
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]

# Preserve the manifest bytes, including the creation timestamp from Helm.
oras cp --from-plain-http --to-oci-layout "$repository@$digest" "$stage/chart-layout:$VERSION"
tar -C "$stage/chart-layout" -cf "$output/chart.tar" oci-layout index.json blobs
test "$(oras manifest fetch --oci-layout --descriptor "$output/chart.tar:$VERSION" | jq -er .digest)" = "$digest"

jq -n --arg reference "oci://$CHART_REPOSITORY" --arg digest "$digest" --arg file "arka-$VERSION.tgz" \
  '{reference: $reference, digest: $digest, file: $file}' > "$output/chart.json"
