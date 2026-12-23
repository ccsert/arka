#!/usr/bin/env bash
# Test functions are dispatched by client name; cleanup runs through EXIT traps.
# shellcheck disable=SC2329
set -Eeuo pipefail
umask 077

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$script_dir/.." && pwd)"
clients=auto
mode=local
all_clients=(raw maven npm pypi oci go cargo helm conan)
report_json='' report_md='' strict=false
while (($#)); do
  case "$1" in
    --clients=*) clients=${1#*=} ;;
    --mode=*) mode=${1#*=} ;;
    --fail-on-missing-tool) strict=true ;;
    --report-json|--report-md)
      [[ ${2:-} && $2 != --* ]] || { echo "Expected a path after $1" >&2; exit 2; }
      if [[ $1 == --report-json ]]; then report_json=$2; else report_md=$2; fi
      shift ;;
    -h|--help)
      cat <<'USAGE'
Usage: scripts/cli-matrix.sh [--clients=auto|all|raw,maven,npm,pypi,oci,go,cargo,helm,conan] [--mode=local|docker]
       [--fail-on-missing-tool] [--report-json FILE] [--report-md FILE]
With ARKA_URL set, run against that server using ARKA_MATRIX_USER/PASSWORD.
Otherwise start bin/arka against ARKA_DATABASE_URL and ARKA_S3_ENDPOINT on a free port.
Presigning defaults to true; set ARKA_STORAGE_PRESIGN_REDIRECT=false to test streaming.
Set ARKA_MATRIX_MAVEN_CENTRAL to use a Maven Central mirror.
Docker uses host networking by default; set ARKA_MATRIX_DOCKER_NETWORK plus database and
RustFS addresses reachable on that network when running on a Compose network.
Markdown is also appended to GITHUB_STEP_SUMMARY when set.
Strict mode requires every selected client to pass.
USAGE
      exit 0 ;;
    *) printf 'Unknown argument: %s\n' "$1" >&2; exit 2 ;;
  esac
  shift
done
case $mode in
  local) ;;
  docker) [[ $clients != auto ]] || clients=all ;;
  *) echo "Unknown mode: $mode" >&2; exit 2 ;;
esac

if [[ $clients == auto || $clients == all ]]; then
  requested=("${all_clients[@]}")
else
  IFS=, read -r -a requested <<< "$clients"
fi
formats=()
seen=,
for client_name in "${requested[@]}"; do
  case "$client_name" in
    curl) client_name=raw ;;
    mvn) client_name=maven ;;
    pip|twine) client_name=pypi ;;
    crane) client_name=oci ;;
  esac
  [[ $client_name && " ${all_clients[*]} " == *" $client_name "* ]] || {
    echo "Unknown client: $client_name" >&2; exit 2;
  }
  if [[ $seen != *",$client_name,"* ]]; then
    formats+=("$client_name")
    seen+="$client_name,"
  fi
done
if [[ $seen == , ]]; then echo 'No clients selected' >&2; exit 2; fi
format_csv=$(IFS=,; echo "${formats[*]}")
report_dir=${ARKA_CLI_MATRIX_ROWS_DIR:-}
if [[ ! $report_dir ]]; then
  command -v python3 >/dev/null || { echo 'Required reporting tool missing: python3' >&2; exit 2; }
  report_dir=$(mktemp -d)
  report_args=()
  if [[ $report_json ]]; then report_args+=(--report-json "$report_json"); fi
  if [[ $report_md ]]; then report_args+=(--report-md "$report_md"); fi
  if "$strict"; then report_args+=(--require-complete); fi
  owns_report=true
else
  owns_report=false
fi
rows="$report_dir/fast.tsv"
if "$owns_report"; then : >"$rows"; fi

record() { printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$rows"; }
finish() {
  local rc=$1 report_rc=0
  trap - EXIT
  if "$owns_report"; then
    python3 "$script_dir/cli-matrix-report.py" --name 'Fast 9 Real Clients' \
      --rows-dir "$report_dir" --wave "fast=$format_csv" "${report_args[@]+"${report_args[@]}"}" || report_rc=$?
    rm -rf "$report_dir" || report_rc=$?
    if ((rc == 0 && report_rc != 0)); then rc=1; fi
  fi
  exit "$rc"
}
trap 'finish "$?"' EXIT

if [[ $mode == docker ]]; then
  if ! command -v docker >/dev/null; then
    for name in "${formats[@]}"; do record "$name" MISSING_TOOL 'Required tool missing: docker'; done
    exit 2
  fi
  image=arka-cli-matrix:local
  docker_pid=''
  stop_docker() {
    local signal=$1 status=$2
    trap '' INT TERM
    if [[ -n $docker_pid ]]; then
      kill -s "$signal" "$docker_pid" 2>/dev/null || true
      wait "$docker_pid" || true
    fi
    exit "$status"
  }
  trap 'stop_docker INT 130' INT
  trap 'stop_docker TERM 143' TERM
  # With job control enabled, asynchronous Docker children inherit a usable SIGINT disposition.
  set -m
  docker build -t "$image" -f "$root/scripts/cli-matrix.Dockerfile" "$root/scripts" &
  docker_pid=$!
  set +m
  wait "$docker_pid" || exit "$?"
  docker_pid=''
  docker_args=()
  if "$strict"; then docker_args+=(--fail-on-missing-tool); fi
  set -m
  docker run --rm --init --network "${ARKA_MATRIX_DOCKER_NETWORK:-host}" \
    -e ARKA_URL -e ARKA_DATABASE_URL -e ARKA_S3_ENDPOINT -e ARKA_S3_REGION \
    -e ARKA_S3_ACCESS_KEY -e ARKA_S3_SECRET_KEY -e ARKA_S3_PUBLIC_ENDPOINT \
    -e ARKA_MATRIX_USER -e ARKA_MATRIX_PASSWORD -e ARKA_MATRIX_MAVEN_CENTRAL \
    -e ARKA_STORAGE_PRESIGN_REDIRECT -e ARKA_CLI_MATRIX_ROWS_DIR=/matrix-results \
    -v "$report_dir:/matrix-results" -v "$root:/source:ro" "$image" bash -ec '
      if [[ -z ${ARKA_URL:-} ]]; then
        cd /source
        # The mounted checkout can belong to a different UID than the container user.
        go build -buildvcs=false -o /tmp/arka ./cmd/arka
        export ARKA_MATRIX_BIN=/tmp/arka
      fi
      exec /source/scripts/cli-matrix.sh "$@"
    ' matrix "--clients=$format_csv" "${docker_args[@]+"${docker_args[@]}"}" &
  docker_pid=$!
  set +m
  wait "$docker_pid" || exit "$?"
  docker_pid=''
  exit 0
fi

have() { command -v "$1" >/dev/null; }
for tool in curl jq python3; do
  if ! have "$tool"; then
    for name in "${formats[@]}"; do record "$name" MISSING_TOOL "Required tool missing: $tool"; done
    exit 2
  fi
done
client_available() {
  case "$1" in
    raw) have curl ;;
    maven) have mvn ;;
    npm) have npm && have node ;;
    pypi) have twine && python3 -m pip --version >/dev/null 2>&1 &&
      python3 -c 'import setuptools, wheel' >/dev/null 2>&1 ;;
    oci) have crane ;;
    go) have go ;;
    cargo) have cargo ;;
    helm) have helm ;;
    conan) have conan ;;
    *) return 2 ;;
  esac
}

selected=()
missing=false
for client_name in "${formats[@]}"; do
  if client_available "$client_name"; then
    selected+=("$client_name")
  else
    record "$client_name" MISSING_TOOL 'Client or fixture dependencies unavailable'
    missing=true
  fi
done
[[ ${#selected[@]} -gt 0 ]] || exit 2

work="$(mktemp -d)"
suffix="mx$(python3 -c 'import secrets; print(secrets.token_hex(5))')"
url="${ARKA_URL:-}"
url=${url%/}
user="${ARKA_MATRIX_USER:-admin}"
password="${ARKA_MATRIX_PASSWORD:-arka-admin-dev}"
presign="${ARKA_STORAGE_PRESIGN_REDIRECT:-true}"
server_pid=
schema=
bucket=
admin_token=
api_token=
repo_ids="$work/repositories"
touch "$repo_ids"

http() { curl --silent --show-error --max-time 60 "$@"; }
api() { http --fail-with-body -H "Authorization: Bearer $admin_token" "$@"; }
json_post() { http --fail-with-body -H 'Content-Type: application/json' -d "$1" "$2"; }

pg() {
  if command -v psql >/dev/null; then
    psql "$db" -X -v ON_ERROR_STOP=1 "$@"
  else
    docker compose --project-directory "$root" exec -T postgres \
      psql "$compose_db" -X -v ON_ERROR_STOP=1 "$@"
  fi
}

s3() {
  # Cleanup uses bodyless requests. Older curl releases omit this header unless set explicitly.
  http --aws-sigv4 "aws:amz:${ARKA_S3_REGION:-us-east-1}:s3" -u "$s3_access:$s3_secret" \
    -H 'x-amz-content-sha256: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855' "$@"
}

cleanup() {
  local status=$? cleanup_failed=0
  trap - EXIT
  set +e
  if [[ -n $admin_token ]]; then
    while IFS= read -r repo_id; do
      api -X DELETE "$url/api/v1/repositories/$repo_id" >/dev/null || cleanup_failed=1
    done < <(awk '{ rows[NR]=$0 } END { for (i=NR; i>0; i--) print rows[i] }' "$repo_ids")
    if [[ -s $work/token-id ]]; then
      api -X DELETE "$url/api/v1/tokens/$(cat "$work/token-id")" >/dev/null || cleanup_failed=1
    fi
  fi
  if [[ -n $server_pid ]]; then
    kill "$server_pid" 2>/dev/null
    wait "$server_pid" 2>/dev/null
  fi
  if [[ -n $schema ]]; then
    pg -q -c "DROP SCHEMA IF EXISTS $schema CASCADE" >"$work/postgres-cleanup.log" 2>&1 || {
      cat "$work/postgres-cleanup.log" >&2
      cleanup_failed=1
    }
  fi
  if [[ -n $bucket ]]; then
    # The bucket belongs to this invocation. Its contents include uploads abandoned mid-test.
    local bucket_url="$s3_endpoint/$bucket" result
    result=$(s3 -o "$work/s3-list.xml" -w '%{http_code}' "$bucket_url?list-type=2") || cleanup_failed=1
    if [[ $result == 200 ]]; then
      python3 -c '
import sys, urllib.parse, xml.etree.ElementTree as ET
for key in ET.parse(sys.argv[1]).findall(".//{*}Contents/{*}Key"):
    print(urllib.parse.quote(key.text, safe="/"))
' "$work/s3-list.xml" >"$work/s3-keys" || cleanup_failed=1
      while IFS= read -r key; do
        s3 --fail -X DELETE "$bucket_url/$key" >/dev/null || cleanup_failed=1
      done <"$work/s3-keys"
      s3 --fail -X DELETE "$bucket_url" >/dev/null || cleanup_failed=1
    elif [[ $result != 404 ]]; then
      echo "Could not list temporary RustFS bucket (HTTP $result)" >&2
      cleanup_failed=1
    fi
  fi
  if ((status == 0)); then status=$cleanup_failed; fi
  if [[ $status != 0 && -s $work/arka.log ]]; then
    tail -60 "$work/arka.log" >&2
  fi
  rm -rf "$work"
  finish "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [[ -z $url ]]; then
  bin="${ARKA_MATRIX_BIN:-$root/bin/arka}"
  [[ -x $bin ]] || { echo 'Run make build to create bin/arka' >&2; exit 2; }
  db="${ARKA_DATABASE_URL:-postgres://arka:arka-dev-password@127.0.0.1:5439/arka?sslmode=disable}"
  if ! have psql; then
    have docker || { echo 'Install psql, or start the repository Compose PostgreSQL service' >&2; exit 2; }
    compose_db="$(python3 - "$db" <<'PY'
import sys
from urllib.parse import urlsplit, urlunsplit
db = urlsplit(sys.argv[1])
if db.hostname not in {"localhost", "127.0.0.1"} or db.port != 5439:
    sys.exit("psql is required for PostgreSQL outside the local Compose service")
auth, _, _ = db.netloc.rpartition("@")
print(urlunsplit(db._replace(netloc=(auth + "@" if auth else "") + "127.0.0.1:5432")))
PY
)"
  fi
  schema="matrix_$suffix"
  pg -q -c "CREATE SCHEMA $schema"
  matrix_db="$(python3 - "$db" "$schema" <<'PY'
import sys
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit
db = urlsplit(sys.argv[1])
params = dict(parse_qsl(db.query))
params["search_path"] = sys.argv[2] + ",public"
print(urlunsplit(db._replace(query=urlencode(params))))
PY
)"
  port="$(python3 - <<'PY'
import socket
with socket.socket() as sock:
    sock.bind(("127.0.0.1", 0))
    print(sock.getsockname()[1])
PY
)"
  url="http://127.0.0.1:$port"
  s3_endpoint="${ARKA_S3_ENDPOINT:-http://127.0.0.1:9000}"
  s3_endpoint=${s3_endpoint%/}
  s3_access="${ARKA_S3_ACCESS_KEY:-arka-rustfs}"
  s3_secret="${ARKA_S3_SECRET_KEY:-arka-rustfs-dev-password}"
  bucket="arka-$suffix"
  ARKA_DATABASE_URL="$matrix_db" ARKA_LISTEN_ADDR="127.0.0.1:$port" ARKA_BASE_URL="$url" \
    ARKA_CREDENTIAL_KEY="$(python3 -c 'import secrets; print(secrets.token_hex(32))')" \
    ARKA_AUTH_SIGNING_KEY="$(python3 -c 'import secrets; print(secrets.token_hex(32))')" \
    ARKA_BOOTSTRAP_ADMIN_USER="$user" ARKA_BOOTSTRAP_ADMIN_PASSWORD="$password" \
    ARKA_STORAGE_DRIVER=s3 ARKA_STORAGE_PRESIGN_REDIRECT="$presign" ARKA_STORAGE_PRESIGN_MIN_BYTES=0 \
    ARKA_S3_ENDPOINT="$s3_endpoint" ARKA_S3_BUCKET="$bucket" ARKA_S3_AUTO_CREATE_BUCKET=true \
    ARKA_S3_PATH_STYLE=true ARKA_S3_ACCESS_KEY="$s3_access" ARKA_S3_SECRET_KEY="$s3_secret" \
    "$bin" serve >"$work/arka.log" 2>&1 &
  server_pid=$!
fi

for ((attempt=0; attempt<120; attempt++)); do
  if curl -fs --max-time 2 "$url/api/v1/health" | jq -e '.status == "ok"' >/dev/null; then
    break
  fi
  if [[ -n $server_pid ]]; then
    kill -0 "$server_pid" 2>/dev/null || { echo 'Arka exited during startup' >&2; exit 1; }
  fi
  sleep 0.5
done
[[ $attempt -lt 120 ]] || { echo 'Arka readiness timed out' >&2; exit 1; }
printf 'Arka endpoint: %s (presign=%s)\n' "$url" "$presign"
admin_token="$(json_post "$(jq -cn --arg u "$user" --arg p "$password" '{username:$u,password:$p}')" \
  "$url/api/v1/auth/login" | jq -er '.token')"
token_response="$(api -H 'Content-Type: application/json' \
  -d "$(jq -cn --arg name "$suffix" '{name:$name,expiresInDays:1}')" "$url/api/v1/tokens")"
jq -er '.token.id' <<< "$token_response" >"$work/token-id"
api_token="$(jq -er '.plaintext' <<< "$token_response")"
unset token_response

create_repo() {
  local name=$1 format=$2 type=${3:-hosted} members=${4:-'[]'} anonymous=${5:-true}
  local repo_id
  repo_id="$(api -H 'Content-Type: application/json' \
    -d "$(jq -cn --arg name "$name" --arg format "$format" --arg type "$type" \
          --argjson anonymous "$anonymous" --argjson members "$members" \
          '{name:$name,format:$format,type:$type,anonymousRead:$anonymous,memberIds:$members}')" \
    "$url/api/v1/repositories" | jq -er '.id')"
  printf '%s\n' "$repo_id" >>"$repo_ids"
  printf '%s\n' "$repo_id"
}

put() { http --fail-with-body -u "$user:$api_token" --upload-file "$1" "$2" >/dev/null; }

header() {
  awk -v name="$1" 'tolower($1) == tolower(name) ":" { sub(/^[^:]*:[ \t]*/, ""); sub(/\r$/, ""); value=$0 } END { print value }' "$2"
}

expect_presign() {
  local target=$1 code
  shift
  code="$(http -o /dev/null -D headers -w '%{http_code}' "$@" "$target")"
  if [[ $presign == true ]]; then
    [[ $code == 302 && $(header X-Arka-Offload headers) == presign ]]
    [[ $(header Location headers) == http*X-Amz-Algorithm=AWS4-HMAC-SHA256* ]]
  else
    [[ $code == 200 && -z $(header Location headers) ]]
  fi
}

test_raw() {
  local repo="$suffix-raw" target code etag
  create_repo "$repo" raw >/dev/null
  target="$url/repository/$repo/payload.bin"
  printf '0123456789abcdefghijklmnop-%s\n' "$suffix" > payload.bin
  put payload.bin "$target"
  expect_presign "$target"
  http --fail --location -o received "$target"
  cmp payload.bin received
  code="$(http --range 0-15 -D headers -o part -w '%{http_code}' "$target")"
  [[ $code == 206 && $(header Content-Range headers) == "bytes 0-15/$(wc -c < payload.bin | tr -d ' ')" ]]
  head -c 16 payload.bin | cmp - part
  etag="$(header ETag headers)"
  [[ -n $etag ]]
  code="$(http -H "If-None-Match: $etag" -o unchanged -w '%{http_code}' "$target")"
  [[ $code == 304 && ! -s unchanged ]]
}

test_maven() {
  local release="$suffix-release" snapshot="$suffix-snapshot" group="$suffix-group"
  local release_id snapshot_id repository artifact version
  export MATRIX_MVN_CENTRAL="${ARKA_MATRIX_MAVEN_CENTRAL:-https://repo.maven.apache.org/maven2}"
  cat > settings.xml <<'XML'
<settings>
  <mirrors><mirror><id>matrix-central</id><mirrorOf>central</mirrorOf><url>${env.MATRIX_MVN_CENTRAL}</url></mirror></mirrors>
  <servers>
    <server>
      <id>matrix</id>
      <username>${env.MATRIX_MVN_USER}</username>
      <password>${env.MATRIX_MVN_TOKEN}</password>
    </server>
  </servers>
</settings>
XML
  mkdir -p src/main/resources
  printf '%s\n' "$suffix" >src/main/resources/matrix.txt
  cat >pom.xml <<XML
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>dev.arka.$suffix</groupId><artifactId>matrix</artifactId><version>1.0.0</version>
  <properties><project.build.sourceEncoding>UTF-8</project.build.sourceEncoding></properties>
  <build><plugins>
    <plugin><artifactId>maven-resources-plugin</artifactId><version>3.3.1</version></plugin>
    <plugin><artifactId>maven-compiler-plugin</artifactId><version>3.13.0</version></plugin>
    <plugin><artifactId>maven-surefire-plugin</artifactId><version>3.5.2</version></plugin>
    <plugin><artifactId>maven-jar-plugin</artifactId><version>3.4.2</version></plugin>
    <plugin><artifactId>maven-install-plugin</artifactId><version>3.1.3</version></plugin>
    <plugin><artifactId>maven-deploy-plugin</artifactId><version>3.1.4</version></plugin>
  </plugins></build>
</project>
XML
  local -a maven=(mvn -B -ntp -s "$PWD/settings.xml" "-Dmaven.repo.local=$PWD/local")
  # shellcheck source=scripts/cli-matrix-maven.sh
  source "$script_dir/cli-matrix-maven.sh"
  prepare_maven_plugins
  # Keep the same mirror ID for Maven's provenance checks, but never send
  # fixture coordinates to Central during the live deploy and resolution.
  mkdir empty-central
  MATRIX_MVN_CENTRAL=$(python3 -c 'from pathlib import Path; print(Path("empty-central").resolve().as_uri())')
  printf 'Maven: testing Arka deploy and resolution with Central disconnected\n'
  release_id="$(create_repo "$release" maven)"
  snapshot_id="$(create_repo "$snapshot" maven)"
  create_repo "$group" maven group "$(jq -cn --args '$ARGS.positional' "$release_id" "$snapshot_id")" >/dev/null
  export MATRIX_MVN_USER="$user" MATRIX_MVN_TOKEN="$api_token"
  "${maven[@]}" -DskipTests "-DaltDeploymentRepository=matrix::$url/repository/$release/" deploy
  sed 's|<version>1.0.0</version>|<version>1.0.1-SNAPSHOT</version>|' pom.xml > snapshot.xml
  "${maven[@]}" -f snapshot.xml -DskipTests "-DaltDeploymentRepository=matrix::$url/repository/$snapshot/" deploy

  # Dependency Plugin should resolve each copy from its requested remote, with empty fixture coordinates.
  mkdir consumer
  cp pom.xml consumer/pom.xml
  for repository in "$release" "$snapshot" "$group"; do
    for version in 1.0.0 1.0.1-SNAPSHOT; do
      [[ $repository != "$release" || $version == 1.0.0 ]] || continue
      [[ $repository != "$snapshot" || $version == 1.0.1-SNAPSHOT ]] || continue
      artifact="local/dev/arka/$suffix/matrix/$version/matrix-$version.jar"
      rm -rf "local/dev/arka/$suffix"
      "${maven[@]}" -f consumer/pom.xml -U org.apache.maven.plugins:maven-dependency-plugin:3.8.1:get \
        "-Dartifact=dev.arka.$suffix:matrix:$version" -Dtransitive=false \
        "-DremoteRepositories=matrix::default::$url/repository/$repository/"
      python3 -c 'import sys, zipfile; assert zipfile.ZipFile(sys.argv[1]).read("matrix.txt").decode() == sys.argv[2] + "\n"' "$artifact" "$suffix"
    done
  done
}

test_npm() {
  local repo="$suffix-npm" registry name="arka-$suffix"
  create_repo "$repo" npm >/dev/null
  registry="$url/repository/$repo/"
  export NPM_CONFIG_USERCONFIG="$PWD/npmrc" NPM_CONFIG_CACHE="$PWD/cache" NPM_CONFIG_REGISTRY="$registry"
  export MATRIX_NPM_TOKEN="$api_token"
  printf '%s:_authToken=%s\n' "${registry#*:}" "\${MATRIX_NPM_TOKEN}" >"$NPM_CONFIG_USERCONFIG"
  mkdir producer consumer
  (
    cd producer
    jq -cn --arg name "$name" '{name:$name,version:"1.0.0",main:"index.js",description:"Arka CLI fixture"}' >package.json
    printf 'module.exports = "%s"\n' "$suffix" >index.js
    npm publish --ignore-scripts
    npm dist-tag add "$name@1.0.0" candidate
    [[ $(npm view "$name" dist-tags.candidate) == 1.0.0 ]]
    npm search "$name" --json | jq -e --arg name "$name" 'any(.[]; .name == $name)' >/dev/null
  )
  (
    cd consumer
    printf '{"name":"consumer","version":"1.0.0","private":true}\n' >package.json
    npm install "$name@candidate" --ignore-scripts --no-audit --no-fund
    [[ $(node -p 'require(process.argv[1])' "$name") == "$suffix" ]]
  )
}

test_pypi() {
  local repo="$suffix-pypi" package="arka_$suffix"
  create_repo "$repo" pypi >/dev/null
  printf 'VALUE = "%s"\n' "$suffix" >"$package.py"
  cat >pyproject.toml <<TOML
[build-system]
requires = ["setuptools", "wheel"]
build-backend = "setuptools.build_meta"
[project]
name = "$package"
version = "1.0.0"
[tool.setuptools]
py-modules = ["$package"]
TOML
  python3 -c 'from setuptools.build_meta import build_wheel; build_wheel("dist")'
  TWINE_USERNAME="$user" TWINE_PASSWORD="$api_token" twine upload --non-interactive --disable-progress-bar \
    --repository-url "$url/repository/$repo/" dist/*.whl
  PIP_CONFIG_FILE=/dev/null python3 -m pip --isolated --disable-pip-version-check install --no-cache-dir --no-deps \
    --index-url "$url/repository/$repo/simple/" --target install "$package==1.0.0"
  (cd install; python3 -c 'import importlib,sys; assert importlib.import_module(sys.argv[1]).VALUE == sys.argv[2]' "$package" "$suffix")
}

test_oci() {
  local repo="$suffix-oci" registry image token layer platform arch
  create_repo "$repo" oci hosted '[]' false >/dev/null
  registry="${url#*://}"
  image="$registry/$repo/matrix"
  export DOCKER_CONFIG="$PWD/docker"
  mkdir "$DOCKER_CONFIG" one two
  printf 'one-%s\n' "$suffix" >one/one.txt
  printf 'two-%s\n' "$suffix" >two/two.txt
  tar -czf one.tgz -C one one.txt
  tar -czf two.tgz -C two two.txt
  printf '%s\n' "$api_token" | crane auth login "$registry" -u "$user" --password-stdin
  # Build both architecture fixtures locally, with no dependency on a public image.
  crane append --insecure --oci-empty-base -f one.tgz -f two.tgz -o image.tar -t "$image:seed"
  crane push --insecure image.tar "$image:seed"
  for arch in amd64 arm64; do
    crane mutate --insecure --set-platform "linux/$arch" -t "$image:$arch" "$image:seed"
  done
  crane index append --insecure -m "$image:amd64" -m "$image:arm64" -t "$image:multi"
  crane manifest --insecure "$image:multi" | jq -e '[.manifests[].platform.architecture] | sort == ["amd64","arm64"]' >/dev/null

  token="$(http --fail -u "$user:$api_token" --get --data-urlencode 'service=arka' \
    --data-urlencode "scope=repository:$repo/matrix:pull" "$url/v2/token" | jq -er '.token')"
  layer="$(crane manifest --insecure "$image:amd64" | jq -er '.layers[0].digest')"
  expect_presign "$url/v2/$repo/matrix/blobs/$layer" -H "Authorization: Bearer $token"
  http --fail --location -H "Authorization: Bearer $token" -o layer.tgz "$url/v2/$repo/matrix/blobs/$layer"
  [[ "sha256:$(python3 -c 'import hashlib; print(hashlib.sha256(open("layer.tgz","rb").read()).hexdigest())')" == "$layer" ]]
  for arch in amd64 arm64; do
    platform="linux/$arch"
    crane pull --insecure --platform "$platform" "$image:multi" "$arch.tar"
    crane export --insecure --platform "$platform" "$image:multi" "$arch-rootfs.tar"
    tar -xOf "$arch-rootfs.tar" one.txt | cmp one/one.txt -
    tar -xOf "$arch-rootfs.tar" two.txt | cmp two/two.txt -
  done
}

test_go() {
  local repo="$suffix-go" module="example.invalid/$suffix" result
  create_repo "$repo" go >/dev/null
  printf 'module %s\n\ngo 1.20\n' "$module" >module.mod
  printf '{"Version":"v1.0.0","Time":"2024-01-01T00:00:00Z"}\n' >module.info
  printf 'package matrix\nconst Value = "%s"\n' "$suffix" > matrix.go
  python3 - "$module" <<'PY'
import sys, zipfile
with zipfile.ZipFile("module.zip", "w", zipfile.ZIP_DEFLATED) as z:
    z.write("module.mod", sys.argv[1] + "@v1.0.0/go.mod")
    z.write("matrix.go", sys.argv[1] + "@v1.0.0/matrix.go")
PY
  # GOPROXY is a read protocol; Arka's hosted endpoint accepts the three files with PUT.
  for ext in info mod zip; do put "module.$ext" "$url/repository/$repo/$module/@v/v1.0.0.$ext"; done
  export GOPROXY="$url/repository/$repo" GOSUMDB=off GONOPROXY=none GOMODCACHE="$PWD/modcache" GOWORK=off GOENV=off GOFLAGS=-modcacherw
  printf 'module matrix-consumer\n\ngo 1.20\n' >go.mod
  result="$(go mod download -json "$module@v1.0.0")"
  cmp matrix.go "$(jq -er '.Dir' <<< "$result")/matrix.go"
  [[ $(go list -m -versions "$module") == "$module v1.0.0" ]]
}

test_cargo() {
  local repo="$suffix-cargo" crate="arka-$suffix"
  create_repo "$repo" cargo >/dev/null
  export CARGO_HOME="$PWD/cargo-home" CARGO_REGISTRIES_ARKA_TOKEN="$api_token"
  mkdir -p "$CARGO_HOME" producer/src consumer/src
  cat >"$CARGO_HOME/config.toml" <<TOML
[registry]
global-credential-providers = ["cargo:token"]
[registries.arka]
index = "sparse+$url/repository/$repo/"
TOML
  cat >producer/Cargo.toml <<TOML
[package]
name = "$crate"
version = "1.0.0"
edition = "2021"
license = "MIT"
description = "Arka matrix fixture"
TOML
  printf 'pub const VALUE: &str = "%s";\n' "$suffix" >producer/src/lib.rs
  (cd producer; cargo publish --registry arka --allow-dirty)
  cat >consumer/Cargo.toml <<TOML
[package]
name = "matrix-consumer"
version = "1.0.0"
edition = "2021"
[dependencies]
$crate = { version = "=1.0.0", registry = "arka" }
TOML
  printf 'pub fn run() { assert_eq!(%s::VALUE, "%s"); }\n' "${crate//-/_}" "$suffix" >consumer/src/lib.rs
  (cd consumer; cargo fetch; cargo check --offline --locked)
  local fetched=("$CARGO_HOME"/registry/src/*/"$crate-1.0.0"/src/lib.rs)
  cmp producer/src/lib.rs "${fetched[0]}"
}

test_helm() {
  local repo="$suffix-helm" target chart="$suffix-chart"
  create_repo "$repo" helm >/dev/null
  target="$url/repository/$repo"
  export HELM_CONFIG_HOME="$PWD/config" HELM_CACHE_HOME="$PWD/cache" HELM_DATA_HOME="$PWD/data"
  mkdir "$chart" pull
  printf 'apiVersion: v2\nname: %s\nversion: 1.0.0\n' "$chart" >"$chart/Chart.yaml"
  helm package "$chart"
  http --fail-with-body -u "$user:$api_token" -F "chart=@$chart-1.0.0.tgz" "$target/api/charts" >/dev/null
  helm repo add matrix "$target"
  helm pull "matrix/$chart" --version 1.0.0 --destination pull
  cmp "$chart-1.0.0.tgz" "pull/$chart-1.0.0.tgz"
}

test_conan() {
  local repo="$suffix-conan" package="arka_$suffix"
  create_repo "$repo" conan hosted '[]' false >/dev/null
  export CONAN_HOME="$PWD/producer" CONAN_NON_INTERACTIVE=1
  mkdir -p "$CONAN_HOME/profiles"
  local os
  case "$(uname -s)" in
    Darwin) os=Macos ;;
    Linux) os=Linux ;;
    *) echo 'Conan fixture supports macOS and Linux' >&2; return 2 ;;
  esac
  printf '[settings]\nos=%s\nbuild_type=Release\n' "$os" >"$CONAN_HOME/profiles/default"
  cat > conanfile.py <<PY
from pathlib import Path
from conan import ConanFile

class MatrixRecipe(ConanFile):
    name = "$package"
    version = "1.0.0"
    package_type = "header-library"

    def package(self):
        Path(self.package_folder, "matrix.txt").write_text("$suffix", encoding="utf-8")
PY
  local profile="$CONAN_HOME/profiles/default" target="$url/repository/$repo/"
  conan create .
  conan remote add matrix "$target"
  CONAN_PASSWORD_MATRIX="$api_token" conan remote login matrix "$user"
  conan upload "$package/1.0.0" --remote matrix --confirm

  export CONAN_HOME="$PWD/consumer"
  conan remote add matrix "$target"
  CONAN_PASSWORD_MATRIX="$api_token" conan remote login matrix "$user"
  conan install --requires="$package/1.0.0" --remote matrix -pr:h "$profile" -pr:b "$profile" --format=json > installed.json
  local package_dir
  package_dir="$(jq -er --arg name "$package/1.0.0" '.graph.nodes[] | select(.ref | startswith($name + "#")) | .package_folder' installed.json)"
  [[ $(cat "$package_dir/matrix.txt") == "$suffix" ]]
}

result=0
if "$missing" && { "$strict" || [[ $clients != auto ]]; }; then result=2; fi
for client_name in "${selected[@]}"; do
  printf '\n=== %s ===\n' "$client_name"
  mkdir "$work/$client_name"
  # The background subshell keeps errexit enabled while the caller collects every result.
  (cd "$work/$client_name"; "test_$client_name") &
  if wait "$!"; then
    record "$client_name" PASS 'Client assertions passed'
  else
    rc=$?
    case $rc in
      77) record "$client_name" SKIPPED 'Client fixture unavailable' ;;
      127) record "$client_name" MISSING_TOOL 'A command required by this client was not found' ;;
      *) record "$client_name" FAIL "Client exited with status $rc" ;;
    esac
    result=1
  fi
done
exit "$result"
