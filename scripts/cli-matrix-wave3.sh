#!/usr/bin/env bash
# Client programs are single-quoted so variables expand in their container.
# shellcheck disable=SC2016,SC2329
set -euo pipefail
umask 077

root=$(cd "$(dirname "$0")/.." && pwd)
if [[ ${1:-} != --fixture ]]; then
  exec "$root/scripts/cli-matrix-all.sh" --wave wave3 "$@"
fi
[[ $# == 8 ]] || exit 2
host=$2 origin=$3 ca=$4 gateway=$5 project=$6 selected=$7 report=$8
IFS=, read -ra formats <<<"$selected"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$work/build"
touch "$work/results"

phase() { printf '\n== %s\n' "$*" >&2; }
api() { curl --fail-with-body -sS --max-time 30 -u "$ARKA_MATRIX_USER:$ARKA_MATRIX_PASSWORD" "$@"; }
post() { api -H 'Content-Type: application/json' --data-binary "$2" "$host/api/v1/$1"; }
sha() { python3 -c 'import hashlib,sys; print(hashlib.file_digest(open(sys.argv[1],"rb"),"sha256").hexdigest())' "$1"; }

put() {
  local target="$host/repository/$format-origin/$2"
  phase "PUT /repository/$format-origin/$2"
  curl --fail-with-body -sS --max-time 45 -w 'HTTP %{http_code}\n' \
    -H "Authorization: Bearer $token" -T "$1" "$target"
}

assert_private() {
  local code
  code=$(curl -sS --max-time 10 -o private.body -w '%{http_code}' "$host/repository/$format-origin/$1")
  printf '匿名 GET /repository/%s-origin/%s HTTP %s\n' "$format" "$1" "$code"
  if [[ $code != 401 && $code != 403 ]]; then cat private.body; return 1; fi
}

client() {
  local -a trust_mount=()
  if [[ $format == swift ]]; then trust_mount=(-v "$PWD/system-ca.crt:/etc/ssl/certs/ca-certificates.crt:ro"); fi
  docker run --rm --init -i --label "com.ccsert.arka.matrix=$project" \
    --network "container:$gateway" --user "$(id -u):$(id -g)" \
    -v "$PWD:/work" -v "$ca:/matrix-ca.crt:ro" "${trust_mount[@]+"${trust_mount[@]}"}" -w /work \
    -e write -e read_url -e token -e ARKA_MATRIX_USER -e ARKA_MATRIX_PASSWORD \
    --entrypoint /bin/sh "$image" -eu -c '
      export HOME=/work/home CURL_CA_BUNDLE=/matrix-ca.crt SSL_CERT_FILE=/matrix-ca.crt
      export GIT_SSL_CAINFO=/matrix-ca.crt REQUESTS_CA_BUNDLE=/matrix-ca.crt
      export NO_PROXY=matrix.test,127.0.0.1 no_proxy=matrix.test,127.0.0.1
      exec /bin/sh -eu -c "$1"
    ' matrix-client "$1"
}

prepare_client() {
  local var
  case $format in
    raw|ansible|gitlfs|huggingface) image="$project-clients:local" ;;
    cocoapods) image="$project-pod:local" ;;
    conda) image=mambaorg/micromamba:2.3.3 ;;
    cran) image=rocker/r-ver:4.5.2 ;;
    hex) image="$project-hex:local" ;;
    swift) image="$project-swift:local" ;;
    terraform) image=hashicorp/terraform:1.13.5 ;;
  esac
  var=ARKA_MATRIX_IMAGE_$(printf '%s' "$format" | tr '[:lower:]' '[:upper:]')
  image=${!var:-$image}
  phase "准备客户端镜像 $image"
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    case $image in
      "$project-clients:local")
        docker build -t "$image" -f - "$work/build" <<'DOCKER'
FROM python:3.12-alpine
RUN apk add --no-cache curl git git-lfs
RUN pip install --no-cache-dir ansible-core==2.19.9 huggingface-hub==0.34.6
DOCKER
        ;;
      "$project-pod:local")
        docker build -t "$image" -f - "$work/build" <<'DOCKER'
FROM ruby:3.4.4-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends rsync && rm -rf /var/lib/apt/lists/*
RUN gem install --no-document cocoapods -v 1.16.2
DOCKER
        ;;
      "$project-hex:local")
        docker build -t "$image" -f - "$work/build" <<'DOCKER'
FROM elixir:1.18-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
DOCKER
        ;;
      "$project-swift:local")
        docker build -t "$image" -f - "$work/build" <<'DOCKER'
FROM swift:6.2-jammy
RUN apt-get update && apt-get install -y --no-install-recommends zip unzip && rm -rf /var/lib/apt/lists/*
DOCKER
        ;;
      *) docker pull "$image" ;;
    esac
  fi
  if [[ $format == swift ]]; then
    docker run --rm --entrypoint cat "$image" /etc/ssl/certs/ca-certificates.crt >system-ca.crt
    cat "$ca" >>system-ca.crt
  fi
}

test_raw() {
  put payload evidence/payload.bin
  asset=evidence/payload.bin
  assert_private "$asset"
  phase 'curl 冷读取与 SHA-256'
  client 'curl --version | head -1
    curl --fail-with-body -sS --max-time 30 -w "HTTP %{http_code}\n" "$read_url/evidence/payload.bin" -o downloaded || { cat downloaded >&2; exit 1; }
    sha256sum payload downloaded'
  cmp payload downloaded
}

test_ansible() {
  mkdir -p collection/meta
  cp payload collection/README.md
  cat >collection/galaxy.yml <<'YAML'
namespace: matrix
name: probe
version: 1.0.0
readme: README.md
authors: [Arka]
description: Isolated acceptance fixture
license: [MIT]
YAML
  phase 'ansible-galaxy collection build'
  client 'ansible-galaxy --version
    ansible-galaxy collection build collection --output-path /work'
  phase 'ansible-galaxy collection publish（私有 Hosted，Basic，Token 作为密码）'
  ansible_publish_failed=false
  if ! client 'export ANSIBLE_GALAXY_SERVER_LIST=arka ANSIBLE_GALAXY_SERVER_ARKA_URL="$write/api/"
    export ANSIBLE_GALAXY_SERVER_ARKA_USERNAME="$ARKA_MATRIX_USER" ANSIBLE_GALAXY_SERVER_ARKA_PASSWORD="$token"
    ansible-galaxy collection publish matrix-probe-1.0.0.tar.gz --server arka --timeout 25'; then
    ansible_publish_failed=true
    phase '重放官方 Ansible multipart，记录 HTTP 原始响应'
    client 'python -' <<'PY'
import hashlib, os, urllib.error, urllib.request
from ansible.module_utils.urls import prepare_multipart

archive = "matrix-probe-1.0.0.tar.gz"
with open(archive, "rb") as f:
    sha = hashlib.file_digest(f, "sha256").hexdigest()
content_type, body = prepare_multipart({"sha256": sha, "file": {"filename": archive, "mime_type": "application/octet-stream"}})
url = os.environ["write"] + "/api/v3/artifacts/collections/"
request = urllib.request.Request(url, data=body, headers={"Content-Type": content_type, "Authorization": "Bearer " + os.environ["token"]})
try:
    response = urllib.request.urlopen(request, timeout=20)
except urllib.error.HTTPError as error:
    response = error
with response:
    print(f"POST {url} HTTP {response.status}")
    print(response.read().decode(errors="replace"))
PY
    phase '独立诊断归档 PUT 和官方安装'
    put matrix-probe-1.0.0.tar.gz artifacts/matrix-probe-1.0.0.tar.gz
  fi
  asset=artifacts/matrix-probe-1.0.0.tar.gz
  assert_private "$asset"
  phase 'ansible-galaxy collection install → 源 README 字节比对'
  client 'export ANSIBLE_GALAXY_SERVER_LIST=arka ANSIBLE_GALAXY_SERVER_ARKA_URL="$read_url/api/"
    ansible-galaxy collection install "matrix.probe:==1.0.0" --server arka --timeout 25 --no-deps -p /work/installed'
  cmp payload installed/ansible_collections/matrix/probe/README.md
}

test_cocoapods() {
  mkdir -p pod/Sources
  printf 'public let probe = "%s"\n' "$project" >pod/Sources/Probe.swift
  tar -czf ArkaMatrix-1.0.0.tar.gz pod
  asset=pods/ArkaMatrix/1.0.0/ArkaMatrix-1.0.0.tar.gz
  put ArkaMatrix-1.0.0.tar.gz "$asset"
  jq -n --arg url "$read_url/$asset" --arg sha "$(sha ArkaMatrix-1.0.0.tar.gz)" '{
     name:"ArkaMatrix",version:"1.0.0",summary:"Arka matrix fixture",homepage:"https://example.invalid/",
     authors:{Arka:"qa@example.invalid"},license:{type:"MIT",text:"MIT"},platforms:{ios:"13.0"},
     source:{http:$url,sha256:$sha},source_files:"Sources/*.swift",swift_versions:["5.0"]}' >ArkaMatrix.podspec.json
  put ArkaMatrix.podspec.json specs/ArkaMatrix/1.0.0/ArkaMatrix.podspec.json
  assert_private "$asset"
  printf "source '%s/'\nplatform :ios, '13.0'\ninstall! 'cocoapods', :integrate_targets => false\ntarget 'Demo' do\n  pod 'ArkaMatrix', '1.0.0'\nend\n" "$read_url" >Podfile
  phase 'pod repo add-cdn / pod install → 源文件字节比对'
  client 'export CP_HOME_DIR=/work/home/.cocoapods COCOAPODS_DISABLE_STATS=true
    export SSL_CERT_DIR=/nonexistent
    pod --version --allow-root
    pod repo add-cdn arka "$read_url/" --allow-root
    pod install --allow-root --verbose'
  cmp pod/Sources/Probe.swift Pods/ArkaMatrix/Sources/Probe.swift
}

test_conda() {
  mkdir -p pkg/info pkg/share
  cat >pkg/info/index.json <<'JSON'
{"name":"arka-matrix","version":"1.0","build":"0","build_number":0,"subdir":"noarch","noarch":"generic","depends":[]}
JSON
  printf 'share/payload.bin\n' >pkg/info/files
  cp payload pkg/share/payload.bin
  tar -cjf arka-matrix-1.0-0.tar.bz2 -C pkg info share
  asset=noarch/arka-matrix-1.0-0.tar.bz2
  put arka-matrix-1.0-0.tar.bz2 "$asset"
  assert_private "$asset"
  phase 'micromamba create → 安装文件与缓存归档字节比对'
  client 'export MAMBA_ROOT_PREFIX=/work/cache CONDA_SSL_VERIFY=/matrix-ca.crt
    micromamba --version
    printf "ssl_verify: /matrix-ca.crt\nrepodata_use_zst: false\n" >condarc
    micromamba --rc-file /work/condarc create -y --override-channels -c "$read_url" -p /work/installed arka-matrix=1.0
    cmp arka-matrix-1.0-0.tar.bz2 cache/pkgs/arka-matrix-1.0-0.tar.bz2'
  cmp payload installed/share/payload.bin
}

test_cran() {
  mkdir -p arkamatrix/inst
  cp payload arkamatrix/inst/payload.bin
  cat >arkamatrix/DESCRIPTION <<'DESCRIPTION'
Package: arkamatrix
Type: Package
Title: Arka Matrix Test
Version: 1.0.0
Author: Arka Example
Maintainer: Arka Example <qa@example.invalid>
Description: Minimal package for testing registry installation.
License: MIT
Encoding: UTF-8
DESCRIPTION
  touch arkamatrix/NAMESPACE
  phase 'R CMD build'
  client 'R --version | head -1; R CMD build --no-manual arkamatrix'
  asset=src/contrib/arkamatrix_1.0.0.tar.gz
  put arkamatrix_1.0.0.tar.gz "$asset"
  assert_private "$asset"
  phase 'R install.packages → 已安装内容和已下载归档字节比对'
  mkdir installed downloads
  client 'Rscript --vanilla -e '\''options(timeout=25); install.packages("arkamatrix", repos=Sys.getenv("read_url"), lib="installed", type="source", destdir="downloads"); stopifnot(as.character(packageVersion("arkamatrix", lib.loc="installed"))=="1.0.0")'\'''
  cmp payload installed/arkamatrix/payload.bin
  cmp arkamatrix_1.0.0.tar.gz downloads/arkamatrix_1.0.0.tar.gz
}

test_gitlfs() {
  local oid
  oid=$(sha payload)
  asset="objects/${oid:0:2}/${oid:2:2}/$oid"
  phase 'git lfs track / git lfs push'
  client 'git lfs version
    git config --global --add safe.directory /work/git-origin
    git config --global --add safe.directory /work/producer
    git config --global --add safe.directory /work/consumer
    git init -b main --bare git-origin
    git init -b main producer
    cd producer
    git config user.name Matrix
    git config user.email matrix@example.invalid
    git config credential.helper '\''!f() { printf "username=%s\npassword=%s\n" "$ARKA_MATRIX_USER" "$token"; }; f'\''
    git config lfs.url "$write"
    git config lfs.locksverify false
    git config "lfs.$write.access" basic
    git lfs install --local
    git lfs track "*.bin"
    cp ../payload payload.bin
    git add .gitattributes payload.bin
    git commit -m fixture
    git remote add origin /work/git-origin
    git lfs push origin main
    GIT_LFS_SKIP_PUSH=1 git push origin main'
  assert_private "$asset"
  phase 'git lfs pull（全新 Git/LFS 缓存）→ SHA-256'
  client 'GIT_LFS_SKIP_SMUDGE=1 git clone --branch main --no-local git-origin consumer
    cd consumer
    git config lfs.url "$read_url"
    git lfs pull
    sha256sum ../payload payload.bin'
  cmp payload consumer/payload.bin
}

test_hex() {
  mkdir -p producer/lib consumer
  phase '为隔离实例配置 Hex RSA 签名并比对公布的公钥'
  local server
  server=$(docker ps -q --filter "label=com.docker.compose.project=$project" --filter 'label=com.docker.compose.service=arka')
  openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$work/hex-signing-key.pem" 2>/dev/null
  openssl pkey -in "$work/hex-signing-key.pem" -pubout >registry-public.pem
  docker exec --user 0 -i "$server" sh -eu -c '
    umask 077
    mkdir -p -m 755 /run/secrets
    cat >/run/secrets/arka_hex_signing_key
    chown arka:arka /run/secrets/arka_hex_signing_key
  ' <"$work/hex-signing-key.pem"
  rm "$work/hex-signing-key.pem"
  curl --fail-with-body -sS --max-time 15 "$host/repository/hex-group/public_key" -o published-public.pem ||
    { cat published-public.pem >&2; return 1; }
  cmp registry-public.pem published-public.pem
  cat >producer/mix.exs <<'ELIXIR'
defmodule ArkaMatrix.MixProject do
  use Mix.Project
  def project, do: [app: :arka_matrix, version: "1.0.0", description: "Matrix fixture",
    package: [licenses: ["MIT"], links: %{"Arka" => "https://example.invalid"}]]
end
ELIXIR
  printf 'defmodule ArkaMatrix do\n  def value, do: "%s"\nend\n' "$project" >producer/lib/arka_matrix.ex
  phase 'mix hex.build 和 mix hex.publish package'
  client 'elixir --version
    SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt mix local.hex 2.7.0 --force
    mix hex.info
    cd producer
    mix hex.build
    export HEX_API_URL="$write/api" HEX_API_KEY="$token" HEX_CACERTS_PATH=/matrix-ca.crt HEX_HTTP_TIMEOUT=20
    mix hex.publish package --yes --no-progress'
  asset=tarballs/arka_matrix-1.0.0.tar
  assert_private "$asset"
  cat >consumer/mix.exs <<'ELIXIR'
defmodule Consumer.MixProject do
  use Mix.Project
  def project, do: [app: :consumer, version: "1.0.0", deps: [{:arka_matrix, "== 1.0.0", repo: "hex-group"}]]
end
ELIXIR
  phase 'mix deps.get → 干净 Hex 缓存下解析、检查归档与安装内容'
  client 'export HEX_HOME=/work/consumer/hex HEX_CACERTS_PATH=/matrix-ca.crt HEX_HTTP_TIMEOUT=20
    mix hex.repo add hex-group "$read_url" --public-key /work/registry-public.pem
    cd consumer; mix deps.get
    cmp ../producer/lib/arka_matrix.ex deps/arka_matrix/lib/arka_matrix.ex
    package=$(find hex -name arka_matrix-1.0.0.tar -type f -print -quit)
    test -n "$package"
    cmp ../producer/arka_matrix-1.0.0.tar "$package"'
}

test_huggingface() {
  local revision=0123456789abcdef0123456789abcdef01234567
  mkdir -p model
  jq -n --arg run "$project" '{model_type:"arka_matrix",run:$run}' >model/config.json
  asset="matrix/probe/resolve/$revision/config.json"
  put model/config.json "$asset"
  assert_private "$asset"
  phase '官方 hf download → 配置文件内容比对'
  client 'export HF_ENDPOINT="$read_url" HF_HOME=/work/cache HF_HUB_DISABLE_TELEMETRY=1 HF_HUB_DISABLE_XET=1
    hf version
    hf download matrix/probe config.json --revision 0123456789abcdef0123456789abcdef01234567 --local-dir /work/downloaded'
  cmp model/config.json downloaded/config.json
}

test_swift() {
  mkdir -p producer/Sources/Probe consumer/Sources/Consumer
  cat >producer/Package.swift <<'SWIFT'
// swift-tools-version:6.0
import PackageDescription
let package = Package(name: "Probe", products: [.library(name: "Probe", targets: ["Probe"])], targets: [.target(name: "Probe")])
SWIFT
  printf 'public let probe = "%s"\n' "$project" >producer/Sources/Probe/Probe.swift
  phase 'swift package-registry login / publish'
  client 'swift --version
    swift package-registry login "$write/login" --username "$ARKA_MATRIX_USER" --password "$token" --netrc --no-confirm'
  swift_publish_failed=false
  if ! client 'cd producer; swift package-registry publish matrix.probe 1.0.0 --url "$write"'; then
    swift_publish_failed=true
    phase '原生 publish 失败，独立诊断 SwiftPM 归档和读取'
    client 'cd producer; swift package archive-source --output /work/probe.zip'
    put probe.zip matrix/probe/1.0.0
  fi
  asset=matrix/probe/1.0.0.zip
  assert_private "$asset"
  cat >consumer/Package.swift <<'SWIFT'
// swift-tools-version:6.0
import PackageDescription
let package = Package(name: "Consumer", dependencies: [.package(id: "matrix.probe", exact: "1.0.0")], targets: [.executableTarget(name: "Consumer", dependencies: [.product(name: "Probe", package: "matrix.probe")])])
SWIFT
  printf 'import Probe\nprint(probe)\n' >consumer/Sources/Consumer/main.swift
  phase 'SwiftPM 冷缓存下配置 Group、解析、构建运行与源文件比对'
  mkdir consumer/home
  client 'export HOME=/work/consumer/home XDG_CACHE_HOME=/work/consumer/cache
    cd consumer
    swift package-registry set --scope matrix "$read_url"
    swift run Consumer >output
    find .build -path "*/Sources/Probe/Probe.swift" -exec cp {} /work/fetched.swift \;'
  [[ $(cat consumer/output) == "$project" ]]
  cmp producer/Sources/Probe/Probe.swift fetched.swift
}

test_terraform() {
  mkdir -p module consumer
  printf 'output "payload" { value = "%s" }\n' "$project" >module/main.tf
  tar -czf probe.tar.gz -C module main.tf
  asset=modules/matrix/probe/local/1.0.0/probe.tar.gz
  put probe.tar.gz "$asset"
  assert_private "$asset"
  printf 'module "probe" {\n  source = "matrix.test/matrix/probe/local"\n  version = "1.0.0"\n}\n' >consumer/main.tf
  phase 'terraform init（HTTPS 服务发现、版本 API 与 Group 模块归档）'
  client 'export CHECKPOINT_DISABLE=1
    terraform version
    curl_bin=$(command -v curl || true)
    if [ -n "$curl_bin" ]; then curl -fsS https://matrix.test/.well-known/terraform.json; fi
    terraform -chdir=consumer init -input=false -no-color
    terraform -chdir=consumer validate -no-color'
  cmp module/main.tf consumer/.terraform/modules/probe/main.tf
}

create_repos() {
  local origin_id hosted_id
  phase '创建私有 Hosted、独立消费 Hosted、Proxy 和 Group'
  origin_id=$(post repositories "{\"name\":\"$format-origin\",\"format\":\"$format\",\"type\":\"hosted\",\"anonymousRead\":false}" | jq -er .id)
  hosted_id=$(post repositories "{\"name\":\"$format-hosted\",\"format\":\"$format\",\"type\":\"hosted\",\"anonymousRead\":true}" | jq -er .id)
  proxy_id=$(post repositories "$(jq -n --arg f "$format" --arg upstream "$write" --arg token "$token" '
    {name:($f+"-proxy"),format:$f,type:"proxy",anonymousRead:true,
     upstream:{url:$upstream,bearerToken:$token,pullThroughPersist:true}}')" | jq -er .id)
  post repositories "$(jq -n --arg f "$format" --arg h "$hosted_id" --arg p "$proxy_id" '
    {name:($f+"-group"),format:$f,type:"group",anonymousRead:true,memberIds:[$h,$p]}')" | jq -e '.id' >/dev/null
  api "$host/api/v1/repositories/$proxy_id/assets" | jq -e '.total == 0' >/dev/null
  printf 'origin=%s proxy=%s\n' "$origin_id" "$proxy_id"
}

run_case() {
  cd "$work/$format"
  mkdir -p home
  export write="$origin/repository/$format-origin" read_url="$origin/repository/$format-group" token
  create_repos
  prepare_client
  printf 'Arka Wave 3 isolated fixture: %s\n' "$project" >payload
  "test_$format"
  phase '回读已从上游写入 Proxy 的归档记录'
  local cached=$asset
  [[ $format != huggingface ]] || cached=models/matrix/probe/resolve/0123456789abcdef0123456789abcdef01234567/config.json
  [[ $format != swift ]] || cached=packages/matrix/probe/1.0.0/matrix.probe-1.0.0.zip
  api --get --data-urlencode "prefix=$cached" "$host/api/v1/repositories/$proxy_id/assets" |
    jq -e --arg path "$cached" '.items[] | select(.path == $path and (.sha256 | length) == 64) | {path,sha256}'
  if [[ $format == swift && $swift_publish_failed == true ]]; then
    phase '原生 SwiftPM multipart 发布失败，直接上传与读取仅用于诊断'
    return 1
  fi
  if [[ $format == ansible && $ansible_publish_failed == true ]]; then
    phase '原生 Galaxy multipart 发布失败，直接上传与读取仅用于诊断'
    return 1
  fi
}

token=$(post tokens '{"name":"wave3-acceptance","expiresInDays":1}' | jq -er .plaintext) || token=''
printf 'FORMAT\tSTATUS\tREASON\n'
result=0
for format in "${formats[@]}"; do
  mkdir "$work/$format"
  log="$work/$format.log"
  rc=0
  if [[ $token ]]; then
    (run_case) >"$log" 2>&1 &
    wait "$!" || rc=$?
  else
    printf '临时 Token 创建失败（POST /api/v1/tokens）\n' >"$log"
    rc=1
  fi
  printf '\n== 网关 HTTP 状态（不含查询参数与认证头）\n' >>"$log"
  docker logs "$gateway" 2>&1 | awk -v name="$format" '
    $2 ~ "^/repository/" name "-" || (name=="terraform" && $2=="/.well-known/terraform.json") {print}
  ' >>"$log" || true
  status=PASS
  case $rc in
    0) ;;
    127) status=MISSING_TOOL; result=1 ;;
    *) status=FAIL; result=1 ;;
  esac
  MATRIX_SECRET=$token python3 - "$format" "$status" "$rc" "$log" >>"$work/results" <<'PY'
import base64, json, os, pathlib, re, sys
fmt, status, rc, log = sys.argv[1:]
data = re.sub(r"\x1b\[[0-9;]*m", "", pathlib.Path(log).read_text(errors="replace"))
for secret in (os.environ["MATRIX_SECRET"], os.environ["ARKA_MATRIX_PASSWORD"]):
    if secret:
        basic = base64.b64encode((os.environ["ARKA_MATRIX_USER"] + ":" + secret).encode()).decode()
        data = data.replace(secret, "[redacted]").replace(basic, "[redacted]")
print(f"[{fmt}]\n{data}", file=sys.stderr)
phases = [line[3:] for line in data.splitlines() if line.startswith("== ")][:-1]
reason = "认证发布、冷 Proxy/Group 客户端读取及内容核验通过" if status == "PASS" else f"{phases[-1] if phases else '初始化'}（exit {rc}）"
print(json.dumps(dict(format=fmt, status=status, reason=reason, diagnostics=data.strip()), ensure_ascii=False))
PY
  printf '%s\t%s\t%s\n' "$format" "$status" "$(tail -1 "$work/results" | jq -r .reason)"
done
jq -s --arg origin "$origin" --arg project "$project" \
  '{origin:$origin,project:$project,timestamp:(now|todateiso8601),results:.}' "$work/results" >"$report"
exit "$result"
