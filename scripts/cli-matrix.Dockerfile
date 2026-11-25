FROM maven:3.9.16-eclipse-temurin-17-noble@sha256:4015718012bbf1113ec6cfae2b950be328d90265ceb60f92b26c3ea7c4d14ee8 AS jvm
FROM golang:1.26.10-bookworm

COPY --from=jvm /opt/java/openjdk /opt/java/openjdk
COPY --from=jvm /usr/share/maven /opt/maven

ARG TARGETARCH
ENV JAVA_HOME=/opt/java/openjdk \
    PATH="/opt/matrix/bin:/opt/maven/bin:/opt/java/openjdk/bin:/opt/node/bin:/opt/rust/bin:${PATH}" \
    CARGO_HOME=/opt/rust RUSTUP_HOME=/opt/rust/toolchains-root RUSTUP_TOOLCHAIN=1.96.0

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl jq postgresql-client python3 python3-venv xz-utils \
    && rm -rf /var/lib/apt/lists/*

RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) node_arch=x64; rust_arch=x86_64 ;; \
      arm64) node_arch=arm64; rust_arch=aarch64 ;; \
      *) echo "Unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    node_archive="node-v24.13.0-linux-$node_arch.tar.xz"; \
    node_url=https://nodejs.org/dist/v24.13.0; \
    rust_url="https://static.rust-lang.org/rustup/archive/1.28.2/$rust_arch-unknown-linux-gnu"; \
    mkdir -p /opt/node; \
    cd /tmp; \
    curl -fsSL "$node_url/$node_archive" -o "$node_archive"; \
    curl -fsSL "$node_url/SHASUMS256.txt" | awk -v name="$node_archive" '$2 == name' > node.sha256; \
    sha256sum -c node.sha256; \
    tar -xJf "$node_archive" -C /opt/node --strip-components=1; \
    curl -fsSL "$rust_url/rustup-init" -o rustup-init; \
    curl -fsSL "$rust_url/rustup-init.sha256" -o rustup.sha256; \
    sha256sum -c rustup.sha256; \
    chmod +x rustup-init; \
    ./rustup-init -y --no-modify-path --profile minimal --default-toolchain "$RUSTUP_TOOLCHAIN"; \
    rm "$node_archive" node.sha256 rustup-init rustup.sha256

RUN python3 -m venv /opt/matrix \
    && /opt/matrix/bin/pip install --no-cache-dir \
      conan==2.22.2 twine==6.2.0 setuptools==80.9.0 wheel==0.45.1 \
    && GOBIN=/opt/matrix/bin go install github.com/google/go-containerregistry/cmd/crane@v0.20.6 \
    && curl -fsSL "https://get.helm.sh/helm-v3.19.0-linux-${TARGETARCH}.tar.gz" -o /tmp/helm.tgz \
    && tar -xzf /tmp/helm.tgz -C /opt/matrix/bin --strip-components=1 "linux-${TARGETARCH}/helm" \
    && rm /tmp/helm.tgz
