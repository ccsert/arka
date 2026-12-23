#!/usr/bin/env bash
set -euo pipefail

# Prove that the exact release archive can move forward, roll back its binary,
# and be reinstalled with the same PostgreSQL database and RustFS objects.
# No production endpoints or credentials are accepted by this harness.
archive=${1:?usage: verify-upgrade-v130.sh path/to/arka-release-linux-amd64.tar.gz version [baseline.tar.gz] [1.3.0|1.4.0]}
version=${2:?pass the expected candidate version without v}
baseline=${3:-}
baseline_version=${4:-1.3.0}
case "$baseline_version" in
  1.3.0) baseline_sha=5525675b595db38236802b2f543de064dcc2249dfd3ed353f83397df401f3ecb ;;
  1.4.0) baseline_sha=628a7eb56331caf34991932c6b7fa2bb7e923eeb9ed9ee942184f7bb1c733dee ;;
  *) echo "Unsupported upgrade baseline" >&2; exit 2 ;;
esac
migrations="$(cd "$(dirname "$0")/../internal/store/postgres/migrations" && printf '%s\n' *.sql | LC_ALL=C sort)"
archive="$(cd "$(dirname "$archive")" && pwd)/$(basename "$archive")"
[[ "$version" =~ ^[0-9]+[.][0-9]+[.][0-9]+([.-][0-9A-Za-z.-]+)?$ ]]
test -s "$archive"
stage=$(mktemp -d "/tmp/arka-upgrade-v130.XXXXXXXX")
name=$(basename "$stage" | tr '[:upper:]' '[:lower:]')
active="$name-server"
db="$name-pg"
s3="$name-s3"
network_id=''
server_ids=()
cleanup(){
  local result=$?
  if ((result)); then
    for id in "${server_ids[@]}"; do docker logs --tail 30 "$id" >&2 || true; done
    docker logs --tail 12 "$db" >&2 || true
  fi
  for id in "${server_ids[@]}"; do docker rm -fv "$id" >/dev/null 2>&1 || true; done
  if [[ -n "$network_id" ]]; then
    for service in "$db" "$s3"; do docker rm -fv "$service" >/dev/null 2>&1 || true; done
    docker network rm "$network_id" >/dev/null || true
  fi
  rm -rf "$stage"
}
trap cleanup EXIT
mkdir "$stage/old" "$stage/new"
if [[ -z "$baseline" ]]; then
  baseline="$stage/baseline.tar.gz"
  curl --retry 4 --retry-all-errors --max-time 180 -fsSL     "https://github.com/ccsert/arka/releases/download/v$baseline_version/arka-v$baseline_version-linux-amd64.tar.gz" -o "$baseline"
fi
test "$(sha256sum "$baseline" | awk '{print $1}')" = "$baseline_sha"
echo "Published v$baseline_version baseline SHA-256: $baseline_sha"
echo "Candidate archive SHA-256: $(sha256sum "$archive" | awk '{print $1}')"
tar -xzf "$baseline" -C "$stage/old"
tar -xzf "$archive" -C "$stage/new"
test -x "$stage/new/bin/arka"
test -x "$stage/new/bin/arkactl"
test -s "$stage/new/console/dist/index.html"

network_id=$(docker network create "$name")
docker run -d --name "$db" --network "$name" --network-alias postgres   -e POSTGRES_DB=arka -e POSTGRES_USER=arka -e POSTGRES_PASSWORD=arka-upgrade-db-fixture   postgres:16-alpine >/dev/null
docker run -d --name "$s3" --network "$name" --network-alias rustfs   -e RUSTFS_VOLUMES=/data -e RUSTFS_ACCESS_KEY=arka-upgrade-fixture   -e RUSTFS_SECRET_KEY=arka-upgrade-rustfs-fixture -e RUSTFS_RPC_SECRET=arka-upgrade-rustfs-rpc-fixture-only   rustfs/rustfs:1.0.4 >/dev/null
for ((i=0; i<60; i++)); do
  if docker exec "$db" pg_isready -h 127.0.0.1 -U arka -d arka >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$db" pg_isready -h 127.0.0.1 -U arka -d arka >/dev/null
psql_fixture(){ docker exec -i "$db" psql -XAt -v ON_ERROR_STOP=1 -U arka -d arka "$@"; }
credential=$(openssl rand -base64 32)
signing=$(openssl rand -hex 32)
admin_password=arka-upgrade-admin-fixture-only
current=''
start(){
  local bundle=$1 expected=$2 address body
  current=$(docker run --platform linux/amd64 -d --name "$active" --network "$name"     -p 127.0.0.1::8080 -v "$stage/$bundle:/release:ro"     -e ARKA_ENV=development -e ARKA_CREDENTIAL_KEY="$credential" -e ARKA_AUTH_SIGNING_KEY="$signing"     -e ARKA_DATABASE_URL=postgres://arka:arka-upgrade-db-fixture@postgres:5432/arka?sslmode=disable     -e ARKA_LISTEN_ADDR=0.0.0.0:8080 -e ARKA_CONSOLE_DIST_DIR=/release/console/dist     -e ARKA_STORAGE_DRIVER=s3 -e ARKA_S3_ENDPOINT=http://rustfs:9000     -e ARKA_S3_ACCESS_KEY=arka-upgrade-fixture -e ARKA_S3_SECRET_KEY=arka-upgrade-rustfs-fixture     -e ARKA_BOOTSTRAP_ADMIN_PASSWORD="$admin_password"     -e ARKA_RETENTION_SCHEDULE_INTERVAL=24h -e ARKA_GC_SCHEDULE_INTERVAL=24h     alpine:3.24 /release/bin/arka serve)
  server_ids+=("$current")
  address=$(docker port "$current" 8080/tcp)
  base="http://$address"
  for ((i=0; i<90; i++)); do
    if body=$(curl --noproxy '*' -fsS --max-time 2 "$base/api/v1/ready" 2>/dev/null) &&
      jq -e --arg v "$expected" '.status=="ready" and (.version | ltrimstr("v"))==$v' <<<"$body" >/dev/null; then
      curl --noproxy '*' -fsS "$base/" > "$stage/served.html"
      cmp "$stage/$bundle/console/dist/index.html" "$stage/served.html"
      echo "Ready: $expected (PostgreSQL, RustFS and packaged Console)"
      return
    fi
    if [[ "$(docker inspect -f '{{.State.Running}}' "$current")" != true ]]; then return 1; fi
    sleep 1
  done
  return 1
}
stop(){
  docker stop "$current" >/dev/null
  # Keep stopped logs until EXIT while releasing the name for the next phase.
  docker rename "$current" "$active-$(printf %.12s "$current")"
}
login(){
  token=$(jq -nc --arg p "$admin_password" '{username:"admin",password:$p}' |
    curl --noproxy '*' -fsS -H 'Content-Type: application/json' --data-binary @- "$base/api/v1/auth/login" | jq -er .token)
}
req(){
  curl --noproxy '*' -fsS -H "Authorization: Bearer $token" "$@"
}
json(){
  local method=$1 path=$2 body=$3
  req -X "$method" -H 'Content-Type: application/json' --data "$body" "$base/$path"
}
# Exercise the packaged client against both sides without relying on a host install.
preflight(){
  ARKA_TOKEN="$token" docker run --rm --platform linux/amd64 --network "container:$current" \
    -v "$stage/new/bin:/candidate:ro" -e ARKA_TOKEN alpine:3.24 \
    /candidate/arkactl --url http://127.0.0.1:8080 retention preflight --json "$@"
}
# Use a fresh member session on every binary. An admin-only readback cannot
# detect lost grants or a path restriction that became repository-wide.
verify_reader(){
  local reader_token root code
  reader_token=$(jq -nc --arg p "$reader_password" '{username:"upgrade-reader",password:$p}' |
    curl --noproxy '*' -fsS -H 'Content-Type: application/json' --data-binary @- "$base/api/v1/auth/login" | jq -er .token)
  root="$base/repository/upgrade-fixture"
  curl --noproxy '*' -fsS -H "Authorization: Bearer $reader_token" "$root/protected.txt" > "$stage/member-read"
  cmp "$stage/protected.txt" "$stage/member-read"
  code=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $reader_token" "$root/old.log")
  [[ $code == 403 ]] || { echo "Out-of-scope read returned $code" >&2; return 1; }
  code=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $reader_token" \
    -X PUT --data-binary 'denied write' "$root/protected.txt")
  [[ $code == 403 ]] || { echo "Read-only write returned $code" >&2; return 1; }
  echo "PASS: scoped member read, denied sibling read and denied write"
}
assets_still_present(){
  verify_reader
  local tag
  for tag in protected.txt old.log; do
    req "$base/repository/upgrade-fixture/$tag" > "$stage/readback"
    cmp "$stage/$tag" "$stage/readback"
  done
}
legacy_rule='{"enabled":true,"maxAgeDays":0,"keepLastVersions":0,"includeRegex":"[.]log$"}'
start old "$baseline_version"
login
repo=$(json POST api/v1/repositories '{"name":"upgrade-fixture","format":"raw","type":"hosted"}' | jq -er .id)
retention="api/v1/repositories/$repo/retention"
# Only exercise the historical direct execution on an empty, disposable repository.
json PUT "$retention" "$legacy_rule" >/dev/null
json POST "$retention/run" '{"dryRun":false}' | jq -e '.deletedAssets==0 and .dryRun==false' >/dev/null
legacy_job=f1000000-0000-4000-8000-000000001401
psql_fixture -c "INSERT INTO async_jobs(id,kind,status,payload,repo_id,run_after,created_by)
  VALUES ('$legacy_job','retention_run','queued','{}','$repo',NOW()+interval '1 day','system')" >/dev/null
before=$(preflight)
cutover=$(jq -er '.to' <<<"$before")
jq -e --arg repo "$repo" --arg job "$legacy_job" '
  any(.items[]; .repoId==$repo and .reason=="legacy_execution") and
  any(.items[]; .jobId==$job and .reason=="unversioned_job")' <<<"$before" >/dev/null
test "$(psql_fixture -c "SELECT status FROM async_jobs WHERE id='$legacy_job'")" = queued
psql_fixture -c "DELETE FROM async_jobs WHERE id='$legacy_job'" >/dev/null
echo "PASS: read-only retention preflight against $baseline_version"
for path in protected.txt old.log; do
  printf 'isolated upgrade fixture: %s\n' "$path" > "$stage/$path"
  req -X PUT -H 'Content-Type: application/octet-stream' --data-binary "@$stage/$path" "$base/repository/upgrade-fixture/$path" >/dev/null
done
reader_password=$(openssl rand -hex 24)
reader=$(json POST api/v1/users "$(jq -nc --arg p "$reader_password" \
  '{username:"upgrade-reader",role:"member",password:$p}')" | jq -er .id)
json PUT "api/v1/repositories/$repo/grants" "$(jq -nc --arg id "$reader" \
  '{userId:$id,permission:"read",pathPrefix:"protected.txt"}')" >/dev/null
assets_still_present
archived_job=f1000000-0000-4000-8000-000000001400
psql_fixture -c "INSERT INTO async_jobs (id,kind,status,payload,attempts,last_error,completed_at) VALUES ('$archived_job','migration_sync','dead_letter','{}',5,'isolated historical failure',NOW())" >/dev/null
stop

start new "$version"
login
# Match the full embedded migration set, including any newly added migrations.
diff -u <(printf '%s\n' "$migrations") <(psql_fixture -c 'SELECT version FROM schema_migrations ORDER BY version COLLATE "C"')
# Old requests must fail without deleting files or scheduling work.
for operation in run enqueue; do
  path="$retention/run"
  body='{"dryRun":false}'
  if [[ $operation == enqueue ]]; then
    path=api/v1/jobs
    body=$(jq -nc --arg repo "$repo" '{kind:"retention_run",repoId:$repo,dryRun:false}')
  fi
  code=$(curl --noproxy '*' -sS -o "$stage/refusal.json" -w '%{http_code}' \
    -H "Authorization: Bearer $token" -H 'Content-Type: application/json' --data "$body" "$base/$path")
  test "$code" = 409
  jq -e '.code=="conflict" and (.requestId | length)>0' "$stage/refusal.json" >/dev/null
done
preflight --since "$cutover" | jq -e --arg repo "$repo" '
  .activeJobsChecked==0 and
  all(.items[]; .reason!="legacy_execution") and
  any(.items[]; .repoId==$repo and .reason=="rejected_run") and
  any(.items[]; .repoId==$repo and .reason=="rejected_enqueue")' >/dev/null
echo "PASS: both unconfirmed requests refused and recorded"
legacy=$(req "$base/$retention")
jq -e '.enabled and .includeRegex=="[.]log$" and (.rules | length)==0' <<<"$legacy" >/dev/null
json POST "$retention/run" '{"dryRun":true}' | jq -e '.dryRun and .deletedPaths==["old.log"]' >/dev/null
assets_still_present

# Both previous releases must treat manual-only cleanup as disabled.
# A v1.3.0 rollback also lacks combined rules, so retain its original check.
manual=false
if [[ "$baseline_version" = 1.4.0 ]]; then manual=true; fi
json PUT "$retention" '{"enabled":true,"manualOnly":'"$manual"',"maxAgeDays":0,"keepLastVersions":0,"includeRegex":"[.]log$","excludeRegex":"^protected","rules":[{"pathPrefix":"protected","includeRegex":"[.]txt$"}]}' |
  jq -e '.enabled and (.rules | length)==1' >/dev/null
json POST "$retention/run" '{"dryRun":true}' | jq -e '.deletedPaths==["old.log"] and .candidates[0].ruleGroups==[1]' >/dev/null
job_before=$(req "$base/api/v1/jobs/$archived_job")
json PUT "api/v1/jobs/$archived_job/acknowledgement" "$(jq -nc --arg updated "$(jq -r .updatedAt <<<"$job_before")"   '{acknowledged:true,reason:"upgrade rehearsal history",expectedUpdatedAt:$updated}')" |
  jq -e '.status=="dead_letter" and .acknowledgedAt and .lastError=="isolated historical failure"' >/dev/null
req "$base/api/v1/jobs/summary" | jq -e '.openFailures==0 and .acknowledgedFailures==1' >/dev/null
stop

# Give the rolled-back scheduler a fresh lease in the isolated DB, not the
# 24-hour lease held by the previous process.
psql_fixture -c "DELETE FROM scheduler_leases WHERE lease_key='schedule:retention'" >/dev/null
start old "$baseline_version"
login
for ((i=0; i<10; i++)); do
  [[ "$(psql_fixture -c "SELECT count(*) FROM scheduler_leases WHERE lease_key='schedule:retention'")" = 1 ]] && break
  sleep 1
done
test "$(psql_fixture -c "SELECT count(*) FROM scheduler_leases WHERE lease_key='schedule:retention'")" = 1
req "$base/$retention" | jq -e '.enabled==false' >/dev/null
code=$(curl --noproxy '*' -sS -o "$stage/rollback-response.json" -w '%{http_code}' -X POST   -H "Authorization: Bearer $token" -H 'Content-Type: application/json'   --data '{"dryRun":false}' "$base/$retention/run")
[[ "$code" = 409 ]]
jq -e '(.detail // "") | contains("disabled")' "$stage/rollback-response.json" >/dev/null
assets_still_present
test "$(psql_fixture -c "SELECT count(*) FROM async_jobs WHERE kind='retention_run' AND repo_id='$repo'")" = 0
# An old client can still see the original dead-letter job. Its old retry
# transition must not carry the acknowledgement into a new attempt.
req "$base/api/v1/jobs/$archived_job" | jq -e '.status=="dead_letter" and .lastError=="isolated historical failure"' >/dev/null
reset_probe=$(psql_fixture <<SQL
BEGIN;
UPDATE async_jobs SET status='queued' WHERE id='$archived_job';
SELECT 'reset=' || (acknowledged_at IS NULL AND acknowledged_by='' AND acknowledgement_reason='') FROM async_jobs WHERE id='$archived_job';
ROLLBACK;
SQL
)
grep -qx 'reset=true' <<<"$reset_probe"
stop

start new "$version"
login
req "$base/$retention" | jq -e --argjson manual "$manual" '.enabled and (.manualOnly // false)==$manual and (.rules | length)==1' >/dev/null
req "$base/api/v1/jobs/$archived_job" | jq -e '.acknowledgementReason=="upgrade rehearsal history" and .status=="dead_letter"' >/dev/null
assets_still_present
echo "PASS: v$baseline_version -> $version -> binary rollback -> $version; stored bytes, scoped grants, legacy defaults, combined rule safety, and failure history verified"
