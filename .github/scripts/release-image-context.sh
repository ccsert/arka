#!/usr/bin/env bash
set -euo pipefail

archives=$1
context=$2
(cd "$archives" && sha256sum --check --strict archive-checksums.txt)
for arch in amd64 arm64; do
  mkdir -p "$context/$arch"
  tar xzf "$archives/arka-$TAG-linux-$arch.tar.gz" -C "$context/$arch" bin
done
tar xzf "$archives/arka-$TAG-linux-amd64.tar.gz" -C "$context" console
# Reuse the production non-root runtime stage and health check.
cat > "$context/Dockerfile" <<'DOCKERFILE'
FROM scratch AS go-builder
ARG TARGETARCH
COPY ${TARGETARCH}/bin/ /out/
FROM scratch AS console-builder
COPY console/dist/ /src/console/dist/
DOCKERFILE
grep -q '^FROM alpine:' Dockerfile
sed -n '/^FROM alpine:/,$p' Dockerfile >> "$context/Dockerfile"
