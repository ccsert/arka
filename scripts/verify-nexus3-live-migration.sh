#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
repo_dir=$(pwd -P)
evidence_root=${ARKA_NEXUS_LIVE_EVIDENCE:-/tmp/arka-bb-nexus3-live}
mkdir -p "$evidence_root"
run_dir=$(mktemp -d "$(cd "$evidence_root" && pwd -P)/run.XXXXXXXX")
chmod 755 "$run_dir"
project="arka-nexus-live-$(basename "$run_dir" | tr '[:upper:].' '[:lower:]-')"
compose=(docker compose -p "$project" -f "$run_dir/compose.yaml")
export LIVE_DIR="$run_dir" LIVE_HARNESS="$repo_dir/scripts/verify_nexus3_live.py"
export LIVE_ARKA_PORT LIVE_CREDENTIAL_KEY
LIVE_CREDENTIAL_KEY=$(python3 -c 'import base64, secrets; print(base64.b64encode(secrets.token_bytes(32)).decode())')
LIVE_ARKA_PORT=$(python3 -c 'import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    assert port not in {8080, 5439}
    print(port)')
printf '%s\n' "$project" > "$run_dir/project"
printf 'Evidence: %s\n' "$run_dir"

cleanup() {
  local result=$1
  trap - EXIT
  set +e
  "${compose[@]}" logs --no-color > "$run_dir/compose.log" 2>&1
  "${compose[@]}" down -v --remove-orphans > "$run_dir/cleanup.log" 2>&1
  local cleanup_status=$?
  local filter="label=com.docker.compose.project=$project"
  local check_status=0
  {
    docker ps -aq --filter "$filter" || check_status=1
    docker volume ls -q --filter "$filter" || check_status=1
    docker network ls -q --filter "$filter" || check_status=1
  } > "$run_dir/residual-resources.txt"
  if [[ $cleanup_status != 0 || $check_status != 0 || -s "$run_dir/residual-resources.txt" ]]; then
    cat "$run_dir/cleanup.log" "$run_dir/residual-resources.txt" >&2
    exit 1
  fi
  exit "$result"
}

cat > "$run_dir/compose.yaml" <<'EOF'
services:
  nexus:
    # Sonatype publishes Nexus Repository 3.76.1-01 under the tag 3.76.1.
    image: sonatype/nexus3:3.76.1@sha256:390b8ec7e712c680ed8b449b766695a7c5ebbf41e489317618e63ca199f2cc09
    platform: linux/amd64
    environment:
      INSTALL4J_ADD_VM_PARAMS: "-Xms768m -Xmx1536m -XX:MaxDirectMemorySize=1024m -Djava.util.prefs.userRoot=/nexus-data/javaprefs"
    ports: ["127.0.0.1::8081"]
    volumes: ["nexus-data:/nexus-data"]
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_DB: arka_live
      POSTGRES_USER: arka_live
      POSTGRES_PASSWORD: live-postgres-password
    ports: ["127.0.0.1::5432"]
    volumes: ["postgres-data:/var/lib/postgresql/data"]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U arka_live -d arka_live"]
      interval: 1s
      timeout: 3s
      retries: 40
  rustfs:
    image: rustfs/rustfs:1.0.4
    platform: linux/amd64
    environment:
      RUSTFS_VOLUMES: /data
      RUSTFS_ADDRESS: 0.0.0.0:9000
      RUSTFS_ACCESS_KEY: arka-live
      RUSTFS_SECRET_KEY: live-rustfs-password
      RUSTFS_RPC_SECRET: live-rustfs-rpc-secret-is-over-32-characters
    ports: ["127.0.0.1::9000"]
    volumes: ["rustfs-data:/data"]
  forwarder:
    image: python:3.12
    command: ["python", "-u", "/harness.py", "forward"]
    volumes:
      - ${LIVE_HARNESS:?}:/harness.py:ro
      - ${LIVE_DIR:?}:/evidence
  arka:
    image: busybox:1.37
    restart: "on-failure:5"
    command: ["/evidence/arka-linux", "serve"]
    ports: ["127.0.0.1:${LIVE_ARKA_PORT:?}:8080"]
    environment:
      ARKA_BASE_URL: http://127.0.0.1:${LIVE_ARKA_PORT:?}
      ARKA_DATABASE_URL: postgres://arka_live:live-postgres-password@postgres:5432/arka_live?sslmode=disable
      ARKA_STORAGE_DRIVER: s3
      ARKA_S3_ENDPOINT: http://rustfs:9000
      ARKA_S3_ACCESS_KEY: arka-live
      ARKA_S3_SECRET_KEY: live-rustfs-password
      ARKA_NEXUS3_COMPAT_ENABLED: "true"
      ARKA_BOOTSTRAP_ADMIN_PASSWORD: live-arka-password
      ARKA_CREDENTIAL_KEY: ${LIVE_CREDENTIAL_KEY:?}
      ARKA_JOB_CONCURRENCY: "5"
      ARKA_JOB_POLL_INTERVAL: 250ms
    volumes: ["${LIVE_DIR:?}:/evidence:ro"]
    depends_on:
      postgres:
        condition: service_healthy
volumes:
  nexus-data:
  postgres-data:
  rustfs-data:
EOF
trap 'cleanup "$?"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"${compose[@]}" up -d nexus postgres rustfs
docker image inspect sonatype/nexus3:3.76.1@sha256:390b8ec7e712c680ed8b449b766695a7c5ebbf41e489317618e63ca199f2cc09 \
  --format '{{json .Config.Labels}}' > "$run_dir/nexus-image-labels.json"
case "$(docker info --format '{{.Architecture}}')" in
  aarch64|arm64) arka_arch=arm64 ;;
  x86_64|amd64) arka_arch=amd64 ;;
  *) printf 'Unsupported Docker architecture\n' >&2; exit 1 ;;
esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arka_arch" go build -o "$run_dir/arka-linux" ./cmd/arka
go build -o "$run_dir/arkactl" ./cmd/arkactl
nexus_port=$("${compose[@]}" port nexus 8081)
postgres_port=$("${compose[@]}" port postgres 5432)
rustfs_port=$("${compose[@]}" port rustfs 9000)
for endpoint in "$nexus_port" "$postgres_port" "$rustfs_port"; do
  case "${endpoint##*:}" in
    8080|5439) printf 'Reserved host port %s\n' "$endpoint" >&2; exit 1 ;;
  esac
done
"${compose[@]}" up -d forwarder arka
export LIVE_NEXUS_URL="http://$nexus_port" LIVE_ARKA_URL="http://127.0.0.1:$LIVE_ARKA_PORT"
export LIVE_COMPOSE_PROJECT="$project"
export LIVE_RUSTFS_URL="http://$rustfs_port"
git rev-parse HEAD > "$run_dir/source-sha"
git diff HEAD | shasum -a 256 > "$run_dir/tracked-patch-sha256"
result=0
python3 "$LIVE_HARNESS" "$@" 2>&1 | tee "$run_dir/verification.log" || result=$?
if [[ ${ARKA_NEXUS_LIVE_GO_TESTS:-0} == 1 ]]; then
  "${compose[@]}" stop arka
  "${compose[@]}" exec -T postgres createdb -U arka_live arka_regression
  export ARKA_TEST_S3_ENDPOINT="$LIVE_RUSTFS_URL" ARKA_TEST_S3_ACCESS_KEY=arka-live
  export ARKA_TEST_S3_SECRET_KEY=live-rustfs-password
  export ARKA_E2E_DATABASE_URL="postgres://arka_live:live-postgres-password@$postgres_port/arka_regression?sslmode=disable"
  ARKA_CREDENTIAL_KEY="$LIVE_CREDENTIAL_KEY" make test-e2e > "$run_dir/test-e2e.log" 2>&1 || result=1
  make test-s3 > "$run_dir/test-s3.log" 2>&1 || result=1
fi
cleanup "$result"
