#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

if [[ -n ${ARKA_CONSOLE_E2E_ARTIFACTS:-} ]]; then
    mkdir -p "$ARKA_CONSOLE_E2E_ARTIFACTS"
    artifact_dir="$(cd "$ARKA_CONSOLE_E2E_ARTIFACTS" && pwd)"
fi

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/arka-console-e2e.XXXXXXXX")"
postgres_container="${work_dir##*/}"
postgres_owned=false
arka_pid=''
nexus_pid=''
scanner_pid=''
playwright_pid=''
db_name=arka_console_e2e
db_password=console-e2e-postgres
admin_password=console-e2e-admin-password

stop_child() {
    local pid=$1 grace_attempts=$2 attempt
    [[ -n $pid ]] || return 0
    if kill -TERM "$pid" 2>/dev/null; then
        for ((attempt=0; attempt<grace_attempts; attempt++)); do
            kill -0 "$pid" 2>/dev/null || break
            sleep 0.25
        done
        kill -KILL "$pid" 2>/dev/null || true
    fi
    wait "$pid" 2>/dev/null || true
}

cleanup() {
    local result=$?
    trap '' INT TERM
    # Playwright workers close their browser when the runner's IPC channel closes.
    stop_child "$playwright_pid" 16
    stop_child "$arka_pid" 80
    stop_child "$nexus_pid" 16
    stop_child "$scanner_pid" 16
    if (( result != 0 )); then
        if "$postgres_owned"; then
            docker logs "$postgres_container" > "$work_dir/postgres.log" 2>&1 || true
        fi
        for log in "$work_dir/arka.log" "$work_dir/nexus.log" "$work_dir/postgres.log" "$work_dir/scanner.log"; do
            [[ -f $log ]] || continue
            tail -n 60 "$log" >&2
            if [[ -n ${artifact_dir:-} ]]; then cp "$log" "$artifact_dir/" || true; fi
        done
    fi
    if "$postgres_owned" && ! docker rm -fv "$postgres_container" >/dev/null; then result=1; fi
    rm -rf "$work_dir"
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

wait_http() {
    local url=$1 pid=$2
    for ((attempt=0; attempt<120; attempt++)); do
        kill -0 "$pid" 2>/dev/null || break
        if curl --noproxy '*' -fsS --max-time 1 "$url" >/dev/null 2>&1; then return 0; fi
        sleep 0.5
    done
    echo "Service did not become ready at $url" >&2
    return 1
}

pnpm --dir console run build --outDir "$work_dir/console" --emptyOutDir
go build -o "$work_dir/arka" ./cmd/arka

pg_port=${ARKA_CONSOLE_E2E_PG_PORT:-}
if [[ -z $pg_port ]]; then
    docker create --name "$postgres_container" --label arka.console-e2e=true \
        -e POSTGRES_DB="$db_name" -e POSTGRES_USER="$db_name" -e POSTGRES_PASSWORD="$db_password" \
        -p 127.0.0.1::5432 postgres:16-alpine >/dev/null
    postgres_owned=true
    docker start "$postgres_container" >/dev/null
    for ((attempt=0; attempt<60; attempt++)); do
        if docker exec "$postgres_container" pg_isready -q -h 127.0.0.1 -U "$db_name" -d "$db_name"; then break; fi
        sleep 1
    done
    docker exec "$postgres_container" pg_isready -h 127.0.0.1 -U "$db_name" -d "$db_name"
    pg_address=$(docker port "$postgres_container" 5432/tcp)
    pg_port=${pg_address##*:}
fi
if [[ ! $pg_port =~ ^[1-9][0-9]{3,4}$ ]] || (( pg_port > 65535 || pg_port == 5439 || pg_port == 8080 )); then
    echo 'An isolated PostgreSQL port is required.' >&2
    exit 1
fi

nexus_url=${ARKA_CONSOLE_E2E_NEXUS_URL:-}
if [[ -z $nexus_url ]]; then
    node console/e2e/nexus-fixture.mjs > "$work_dir/nexus.port" 2> "$work_dir/nexus.log" &
    nexus_pid=$!
    for ((attempt=0; attempt<40; attempt++)); do
        [[ -s $work_dir/nexus.port ]] && break
        kill -0 "$nexus_pid" 2>/dev/null || break
        sleep 0.1
    done
    nexus_port=$(cat "$work_dir/nexus.port")
    [[ $nexus_port =~ ^[0-9]+$ ]] || { echo 'Nexus fixture could not bind.' >&2; exit 1; }
    nexus_url="http://127.0.0.1:$nexus_port"
    wait_http "$nexus_url/service/rest/v1/status" "$nexus_pid"
    unset ARKA_CONSOLE_E2E_NEXUS_USER ARKA_CONSOLE_E2E_NEXUS_PASSWORD ARKA_CONSOLE_E2E_NEXUS_REPOSITORY
fi

# Arka expects an explicit listen address and advertises that URL in its API.
arka_port=$(node --input-type=module -e '
    import { createServer } from "node:net";
    const server = createServer().listen(0, "127.0.0.1", () => {
        const { port } = server.address();
        server.close(() => console.log(port));
    });
')
[[ $arka_port != 8080 && $arka_port != 5439 ]]
arka_url="http://127.0.0.1:$arka_port"

credential_key=$(node -e 'console.log(require("node:crypto").randomBytes(32).toString("base64"))')
signing_key=$(node -e 'console.log(require("node:crypto").randomBytes(32).toString("hex"))')
scanner_token=$(node -e 'console.log(require("node:crypto").randomBytes(24).toString("hex"))')
ARKA_E2E_FIXTURE_SCANNER_TOKEN="$scanner_token" node console/e2e/scanner-fixture.mjs > "$work_dir/scanner.port" 2> "$work_dir/scanner.log" &
scanner_pid=$!
for ((attempt=0; attempt<40; attempt++)); do
    [[ -s $work_dir/scanner.port ]] && break
    kill -0 "$scanner_pid" 2>/dev/null || break
    sleep 0.1
done
scanner_port=$(cat "$work_dir/scanner.port")
[[ $scanner_port =~ ^[0-9]+$ && $scanner_port != 8080 && $scanner_port != 5439 ]]

# Each isolated browser signs in from the same loopback address. Allow the
# full suite to fit inside one minute on fast runners. Production defaults stay unchanged.
env -i ARKA_ENV=development ARKA_LOGIN_RATE_LIMIT_PER_MINUTE=60 ARKA_CREDENTIAL_KEY="$credential_key" ARKA_AUTH_SIGNING_KEY="$signing_key" \
    ARKA_LISTEN_ADDR="127.0.0.1:$arka_port" ARKA_BASE_URL="$arka_url" \
    ARKA_DATABASE_URL="postgres://$db_name:$db_password@127.0.0.1:$pg_port/$db_name?sslmode=disable" \
    ARKA_STORAGE_DRIVER=fs ARKA_STORAGE_FS_ROOT="$work_dir/blobs" ARKA_CONSOLE_DIST_DIR="$work_dir/console" \
    ARKA_BOOTSTRAP_ADMIN_PASSWORD="$admin_password" \
    ARKA_SCANNER_URL="http://127.0.0.1:$scanner_port" ARKA_SCANNER_TOKEN="$scanner_token" ARKA_JOB_POLL_INTERVAL=100ms \
    "$work_dir/arka" serve > "$work_dir/arka.log" 2>&1 &
arka_pid=$!
wait_http "$arka_url/api/v1/ready" "$arka_pid"

fixture_db_container=''
if "$postgres_owned"; then fixture_db_container="$postgres_container"; fi

ARKA_CONSOLE_E2E_FIXTURE_DB_CONTAINER="$fixture_db_container" \
ARKA_CONSOLE_E2E_URL="$arka_url" ARKA_CONSOLE_E2E_ADMIN_PASSWORD="$admin_password" \
    ARKA_CONSOLE_E2E_NEXUS_URL="$nexus_url" \
    ARKA_CONSOLE_E2E_RESULTS="${artifact_dir:-$work_dir}/test-results" TMPDIR="$work_dir" \
    node console/node_modules/@playwright/test/cli.js test --config console/playwright.config.ts "$@" &
playwright_pid=$!
if wait "$playwright_pid"; then
    playwright_pid=''
else
    playwright_result=$?
    playwright_pid=''
    exit "$playwright_result"
fi
