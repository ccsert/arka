# syntax=docker/dockerfile:1

# Stage 1: Build React + Vite Console SPA
FROM node:24-alpine AS console-builder
WORKDIR /src/console
RUN corepack enable pnpm && corepack install --global pnpm@10.32.1
COPY console/package.json console/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY console/ ./
RUN pnpm run build

# Stage 2: Build static Go binaries (arka server + arkactl CLI)
FROM golang:1.27-alpine AS go-builder
ARG GO_LDFLAGS="-s -w"
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="$GO_LDFLAGS" -o /out/arka ./cmd/arka \
 && CGO_ENABLED=0 go build -trimpath -ldflags="$GO_LDFLAGS" -o /out/arkactl ./cmd/arkactl

# Stage 3: Minimal non-root production runtime
FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S arka \
 && adduser -S -G arka -h /app arka \
 && mkdir -p /app/console/dist /data/blobs \
 && chown -R arka:arka /app /data

WORKDIR /app
COPY --from=go-builder /out/arka /usr/local/bin/arka
COPY --from=go-builder /out/arkactl /usr/local/bin/arkactl
COPY --from=console-builder --chown=arka:arka /src/console/dist /app/console/dist

ENV ARKA_CONSOLE_DIST_DIR=/app/console/dist \
    ARKA_LISTEN_ADDR=:8080 \
    ARKA_STORAGE_FS_ROOT=/data/blobs

USER arka
EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/arkactl", "--url", "http://127.0.0.1:8080", "health"]

ENTRYPOINT ["/usr/local/bin/arka"]
CMD ["serve"]
