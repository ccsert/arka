#!/usr/bin/env bash
set -euo pipefail

stage=$1
output=$2
build_id="$TAG/$COMMIT/$CREATED"
mkdir -p "$stage/bin" "$output"
printf 'version=%s\ncommit=%s\nbuilt=%s\n' "$TAG" "$COMMIT" "$CREATED" > "$stage/BUILDINFO"

for os in linux darwin; do
  for arch in amd64 arm64; do
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -buildvcs=true -trimpath -ldflags "$GO_LDFLAGS" \
      -o "$stage/bin/" ./cmd/arka ./cmd/arkactl
    for binary in arka arkactl; do
      test "$(go tool buildid "$stage/bin/$binary")" = "$build_id"
    done
    if [[ $os == "$(go env GOHOSTOS)" && $arch == "$(go env GOHOSTARCH)" ]]; then
      test "$("$stage/bin/arka" --version)" = "$VERSION"
      "$stage/bin/arkactl" version --json |
        jq -e --arg version "$VERSION" --arg commit "$COMMIT" --arg created "$CREATED" \
          '.version == $version and .commit == $commit and .buildDate == $created' >/dev/null
    fi
    tar czf "$output/arka-$TAG-$os-$arch.tar.gz" -C "$stage" bin console BUILDINFO
    tar czf "$output/arkactl-$TAG-$os-$arch.tar.gz" -C "$stage" bin/arkactl BUILDINFO
  done
done
cd "$output"
sha256sum ./*.tar.gz > archive-checksums.txt
sha256sum --check --strict archive-checksums.txt
