#!/usr/bin/env bash
set -euo pipefail

oci_archive=$1
image=$2
digest=$3
kind=$4
version=$5
descriptor=$6

read_blob() {
  tar xOf "$oci_archive" "blobs/sha256/${1#sha256:}"
}

[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]
tar xOf "$oci_archive" index.json | jq -e --arg digest "$digest" '
  [.manifests[].digest] == [$digest]
' >/dev/null
test "$(read_blob "$digest" | sha256sum | cut -d ' ' -f 1)" = "${digest#sha256:}"
index=$(read_blob "$digest")
printf '%s' "$index" | jq -e '
  .mediaType == "application/vnd.oci.image.index.v1+json" and
  ([.manifests[] | select(.platform.os != "unknown") |
    .platform.os + "/" + .platform.architecture] | sort) == ["linux/amd64", "linux/arm64"]
' >/dev/null
for arch in amd64 arm64; do
  platform_digest=$(jq -er --arg arch "$arch" '
    .manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest
  ' <<< "$index")
  attestations=$(jq -er --arg digest "$platform_digest" '
    .manifests[] | select(.annotations["vnd.docker.reference.type"] == "attestation-manifest"
      and .annotations["vnd.docker.reference.digest"] == $digest) | .digest
  ' <<< "$index")
  while IFS= read -r attestation; do
    read_blob "$attestation"
  done <<< "$attestations" | jq -es '
    [.[].layers[] | select(.mediaType == "application/vnd.in-toto+json") |
      .annotations["in-toto.io/predicate-type"]] |
    any(. == "https://spdx.dev/Document") and any(startswith("https://slsa.dev/provenance/"))
  ' >/dev/null
done

stage=$(mktemp -d "${TMPDIR:-/tmp}/arka-image-smoke.XXXXXXXX")
scanner_id=
loaded_images=()
cleanup() {
  if [[ -n $scanner_id ]]; then
    docker logs "$scanner_id" >&2
    docker rm -f "$scanner_id" >/dev/null
  fi
  for image in "${loaded_images[@]}"; do
    docker image rm "$image" >/dev/null
  done
  rm -rf "$stage"
}
trap cleanup EXIT
# Select each architecture from the verified index and use a Docker-compatible archive for execution.
for arch in amd64 arm64; do
  platform="linux/$arch"
  local_image="$kind-release-smoke:$arch-${stage##*.}"
  skopeo --override-os linux --override-arch "$arch" copy "oci-archive:$oci_archive" \
    "docker-archive:$stage/$arch.tar:$local_image"
  docker image load --input "$stage/$arch.tar"
  loaded_images+=("$local_image")
  test "$(docker image inspect "$local_image" --format '{{.Os}}/{{.Architecture}}')" = "$platform"
  if [[ $kind == arka ]]; then
    docker run --rm --pull=never --platform "$platform" "$local_image" openapi |
      jq -e '.openapi | startswith("3.")' >/dev/null
    test "$(docker run --rm --pull=never --platform "$platform" "$local_image" --version)" = "$version"
    docker run --rm --pull=never --platform "$platform" --entrypoint /usr/local/bin/arkactl \
      "$local_image" version --json |
      jq -e --arg version "$version" --arg commit "$COMMIT" --arg created "$CREATED" \
        '.version == $version and .commit == $commit and .buildDate == $created' >/dev/null
  else
    scanner_id=$(docker run --detach --pull=never --platform "$platform" \
      --read-only --tmpfs /tmp:rw,nosuid,nodev,size=1g,mode=1777 \
      --publish 127.0.0.1::8091 --env ARKA_SCANNER_TOKEN=release-smoke-token "$local_image")
    scanner_address=$(docker port "$scanner_id" 8091/tcp)
    # Liveness and tool versions must be available even without a Grype DB.
    curl --fail --silent --show-error --retry 20 --retry-all-errors \
      --retry-delay 1 --max-time 3 "http://$scanner_address/healthz" |
      jq -e --arg version "$version" '.version == $version and .ready == false and .dbReady == false' >/dev/null
    test "$(curl --silent --show-error --max-time 3 --output /dev/null \
      --write-out '%{http_code}' "http://$scanner_address/readyz")" = 503
    curl --fail --silent --show-error --max-time 3 "http://$scanner_address/metrics" > "$stage/scanner.metrics"
    for metric in ready built_at_timestamp_seconds age_seconds max_age_seconds status; do
      grep -Fx "# TYPE arka_scanner_db_$metric gauge" "$stage/scanner.metrics" >/dev/null
    done
    grep -Fx 'arka_scanner_db_ready 0' "$stage/scanner.metrics" >/dev/null
    for tool in syft grype; do
      docker exec "$scanner_id" "$tool" version -o json |
        jq -e '.version | strings | length > 0' >/dev/null
    done
    docker logs "$scanner_id" 2>&1 | grep -F " version=$version commit=$COMMIT buildDate=$CREATED" >/dev/null
    docker rm -f "$scanner_id" >/dev/null
    scanner_id=
  fi
done

jq -n --arg repository "$image" --arg digest "$digest" \
  '{repository: $repository, digest: $digest, platforms: ["linux/amd64", "linux/arm64"]}' > "$descriptor"
