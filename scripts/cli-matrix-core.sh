#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
  cat <<'USAGE'
用法：scripts/cli-matrix-core.sh --base-url URL [--docker-clients] [--formats name[,name...]]
创建本次专用的临时仓库与 Token，分别用 Maven、npm、pip 和 crane 发布及重复读取。
用 ARKA_MATRIX_USER/PASSWORD 提供测试实例的管理员凭据。Maven 插件源可用
ARKA_MATRIX_MAVEN_CENTRAL 覆盖。容器模式默认用 host 网络，可设置 ARKA_MATRIX_DOCKER_NETWORK。
标准输出是 TSV 汇总，客户端日志写入标准错误。退出码 0=全部通过，1=失败，2=缺工具/部分跳过。
USAGE
}

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/cli-matrix-formats.sh
source "$script_dir/cli-matrix-formats.sh"
base=''
selected=$core
docker_clients=false
while (($#)); do
  case "$1" in
    --base-url) [[ $# -ge 2 ]] || { usage >&2; exit 2; }; base=$2; shift ;;
    --base-url=*) base=${1#*=} ;;
    --formats) [[ ${2:-} && $2 != --* ]] || { usage >&2; exit 2; }; selected=$2; shift ;;
    --docker-clients) docker_clients=true ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
  shift
done
base=${base%/}
# All four clients, including Docker Registry V2, use a single public origin.
if [[ ! $base =~ ^https?://(\[[a-fA-F0-9:]+\]|[a-zA-Z0-9.-]+)(:[0-9]+)?$ ]]; then
  echo '--base-url 需要完整的 http(s)://主机[:端口]' >&2; exit 2
fi
matrix_validate_formats "$core" "$selected" || { usage >&2; exit 2; }
IFS=, read -ra formats <<<"$selected"
unavailable() {
  printf 'FORMAT\tSTATUS\tREASON\n'
  for format in "${formats[@]}"; do printf '%s\t%s\t%s\n' "$format" "$1" "$2"; done
}
if "$docker_clients"; then
  if ! command -v docker >/dev/null; then unavailable MISSING_TOOL '缺少 docker'; exit 2; fi
  image=${ARKA_MATRIX_CLIENT_IMAGE:-arka-cli-matrix:local}
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    if ! docker build -t "$image" -f "$script_dir/cli-matrix.Dockerfile" "$script_dir" >&2; then
      unavailable FAIL '客户端镜像构建失败'; exit 1
    fi
  fi
  exec docker run --rm --init --network "${ARKA_MATRIX_DOCKER_NETWORK:-host}" \
    -v "$script_dir:/matrix:ro" -e ARKA_MATRIX_USER -e ARKA_MATRIX_PASSWORD -e ARKA_MATRIX_MAVEN_CENTRAL \
    "$image" /matrix/cli-matrix-core.sh --base-url "$base" --formats "$selected"
fi
for tool in curl jq python3; do
  if ! command -v "$tool" >/dev/null; then unavailable MISSING_TOOL "缺少 $tool"; exit 2; fi
done

work=$(mktemp -d)
suffix="core$(python3 -c 'import secrets; print(secrets.token_hex(5))')"
user=${ARKA_MATRIX_USER:-admin}
password=${ARKA_MATRIX_PASSWORD:-arka-admin-dev}
# Match the authority embedded in download URLs, lockfiles and registry token challenges.
host=${base#*://}
api() { curl -fsS --max-time 45 -u "$user:$password" "$@"; }
post() { api -H 'Content-Type: application/json' -d "$2" "$base/api/v1/$1"; }
# Invoked by the EXIT trap.
# shellcheck disable=SC2329
clean() {
  local status=$? id
  trap - EXIT
  while IFS= read -r id; do
    if ! api -X DELETE "$base/api/v1/repositories/$id" >/dev/null; then
      echo "无法清理仓库 $id" >&2; status=1
    fi
  done < "$work/repos"
  if [[ -s $work/token-id ]]; then
    id=$(cat "$work/token-id")
    api -X DELETE "$base/api/v1/tokens/$id" >/dev/null || { echo "无法撤销 Token $id" >&2; status=1; }
  fi
  rm -rf "$work"
  exit "$status"
}
touch "$work/repos"
trap clean EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

missing() {
  local tool
  case "$1" in
    maven) command -v mvn >/dev/null || echo mvn ;;
    npm) for tool in npm node; do command -v "$tool" >/dev/null || echo "$tool"; done ;;
    pypi)
      python3 -m pip --version >/dev/null 2>&1 || echo pip
      python3 -c 'import setuptools, wheel' 2>/dev/null || echo 'setuptools/wheel' ;;
    oci) command -v crane >/dev/null || echo crane ;;
  esac
  return 0
}
phase() { printf '%s\n' "$*" > "$PWD/phase"; }
create_repo() {
  phase '创建临时 Hosted 仓库'
  post repositories "$(jq -nc --arg n "$repo" --arg f "$1" '{name:$n,format:$f,type:"hosted",anonymousRead:false}')" |
    jq -er .id >>"$work/repos"
}
test_maven() {
  # The existing live test deploys release + SNAPSHOT and evicts the local fixture
  # before each Hosted read and the two repeat reads through their Group.
  phase 'Maven deploy 与 Hosted/Group 两轮解析（含插件下载）'
  ARKA_URL="$base" "$script_dir/cli-matrix.sh" --clients=maven
}
test_npm() {
  create_repo npm
  local registry="$base/repository/$repo/" name="@arka/$suffix" round
  export NPM_CONFIG_USERCONFIG="$PWD/npmrc" NPM_CONFIG_CACHE="$PWD/cache" NPM_CONFIG_REGISTRY="$registry"
  export ARKA_NPM_TOKEN="$token"
  # npm expands the credential reference at runtime.
  # shellcheck disable=SC2016
  printf '%s:_authToken=${ARKA_NPM_TOKEN}\n@arka:registry=%s\n' "${registry#*:}" "$registry" >"$NPM_CONFIG_USERCONFIG"
  mkdir producer consumer
  phase 'npm publish scoped 包'
  jq -nc --arg n "$name" '{name:$n,version:"1.0.0",main:"index.js"}' > producer/package.json
  printf 'module.exports = "%s";\n' "$suffix" > producer/index.js
  (cd producer && npm publish --access public --registry "$registry" --ignore-scripts)
  phase '生成 lockfile 并核对 tarball 地址及 integrity'
  jq -nc --arg n "$name" '{name:"consumer",version:"1.0.0",dependencies:{($n):"1.0.0"}}' >consumer/package.json
  (cd consumer && npm install --package-lock-only --no-audit --no-fund --ignore-scripts)
  jq -e --arg key "node_modules/$name" --arg prefix "$registry" \
    '(.packages[$key].resolved | startswith($prefix)) and (.packages[$key].integrity | startswith("sha"))' \
    consumer/package-lock.json >/dev/null
  for round in 1 2; do
    phase "npm ci 使用独立缓存第 $round 轮"
    (cd consumer && npm ci --cache "$PWD/cache-$round" --no-audit --no-fund --ignore-scripts &&
      node -e 'if(require(process.argv[1])!==process.argv[2]) process.exit(1)' "$name" "$suffix")
  done
}
test_pypi() {
  create_repo pypi
  local package="arka_$suffix" index="$base/repository/$repo" round hostname
  local -a trust=()
  hostname=$(python3 -c 'import sys,urllib.parse; print(urllib.parse.urlsplit(sys.argv[1]).hostname)' "$base")
  if [[ $base == http://* ]]; then trust=(--trusted-host "$hostname"); fi
  export NETRC="$PWD/netrc" PIP_CONFIG_FILE=/dev/null PIP_DISABLE_PIP_VERSION_CHECK=1
  mkdir src
  printf 'machine %s login __token__ password %s\n' "$hostname" "$token" >"$NETRC"
  printf 'VALUE = "%s"\n' "$suffix" >"src/$package.py"
  cat >src/pyproject.toml <<TOML
[build-system]
requires = ["setuptools", "wheel"]
build-backend = "setuptools.build_meta"
[project]
name = "$package"
version = "1.0.0"
[tool.setuptools]
py-modules = ["$package"]
TOML
  phase '构建本地 wheel'
  (cd src && python3 -m pip wheel --no-index --no-deps --no-build-isolation -w ../dist .)
  local wheel=(dist/*.whl)
  phase '上传 wheel'
  if command -v twine >/dev/null; then
    TWINE_USERNAME=__token__ TWINE_PASSWORD="$token" twine upload --non-interactive \
      --disable-progress-bar --repository-url "$index/" "${wheel[0]}"
  else
    curl -fsS --max-time 45 --netrc-file "$NETRC" -F ':action=file_upload' \
      -F "name=$package" -F version=1.0.0 -F "content=@${wheel[0]}" "$index/"
  fi
  for round in 1 2; do
    phase "pip 无缓存安装与 import 第 $round 轮"
    python3 -m pip --isolated --disable-pip-version-check install --no-cache-dir --no-deps \
      --no-input ${trust[@]+"${trust[@]}"} --index-url "$index/simple/" --target "install-$round" "$package==1.0.0"
    (cd "install-$round" && python3 -c 'import sys,importlib; assert importlib.import_module(sys.argv[1]).VALUE == sys.argv[2]' "$package" "$suffix")
  done
}
test_oci() {
  create_repo oci
  local image="$host/$repo/fixture" round digest
  local -a client=(crane)
  if [[ $base == http://* ]]; then client+=(--insecure); fi
  export DOCKER_CONFIG="$PWD/docker"
  mkdir -p "$DOCKER_CONFIG" layer
  printf '%s\n' "$suffix" > layer/fixture.txt
  tar czf layer.tgz -C layer fixture.txt
  phase 'crane 登录、构建与推送本地镜像'
  printf '%s\n' "$token" | "${client[@]}" auth login "$host" -u "$user" --password-stdin
  "${client[@]}" append --oci-empty-base -f layer.tgz -o image.tar -t "$image:one"
  digest=$(crane digest --tarball image.tar)
  "${client[@]}" push image.tar "$image:one"
  [[ $("${client[@]}" digest "$image:one") == "$digest" ]]
  for round in 1 2; do
    phase "crane 按 digest 拉取并校验第 $round 轮"
    "${client[@]}" pull "$image@$digest" "image-$round.tar"
    [[ $(crane digest --tarball "image-$round.tar") == "$digest" ]]
    "${client[@]}" export "$image@$digest" "rootfs-$round.tar"
    tar -xOf "rootfs-$round.tar" fixture.txt | cmp layer/fixture.txt -
  done
}

setup_error=''
if ! code=$(curl -sS --max-time 8 -u "$user:$password" -o "$work/principal" -w '%{http_code}' "$base/api/v1/auth/me"); then
  setup_error='无法连接测试实例 /api/v1/auth/me'
elif [[ $code != 200 ]]; then
  setup_error="测试账号认证返回 HTTP $code"
elif ! jq -e '.authenticated and .role == "admin"' "$work/principal" >/dev/null; then
  setup_error='测试账号缺少建仓所需的管理员角色'
fi
token=
results="$work/results"
printf 'FORMAT\tSTATUS\tREASON\n' > "$results"
exit_code=0
for format in "${formats[@]}"; do
  needs=$(missing "$format" | paste -sd ',' -)
  if [[ -n $needs ]]; then
    printf '%s\tMISSING_TOOL\t缺少 %s\n' "$format" "$needs" >> "$results"
    if ((exit_code == 0)); then exit_code=2; fi
    continue
  fi
  if [[ -n $setup_error ]]; then
    printf '%s\tFAIL\t%s\n' "$format" "$setup_error" >> "$results"
    exit_code=1
    continue
  fi
  if [[ $format != maven && -z $token ]]; then
    if ! post tokens "$(jq -nc --arg n "$suffix" '{name:$n,expiresInDays:1}')" > "$work/token" ||
       ! jq -er '.token.id' "$work/token" > "$work/token-id" ||
       ! token=$(jq -er '.plaintext' "$work/token"); then
      printf '%s\tFAIL\t测试实例或 Token 创建失败\n' "$format" >> "$results"
      exit_code=1
      continue
    fi
  fi
  mkdir "$work/$format"
  repo="$suffix-$format"
  # A separate Bash execution context preserves errexit inside each case.
  (
    cd "$work/$format"
    case "$format" in
      maven) test_maven ;;
      npm) test_npm ;;
      pypi) test_pypi ;;
      oci) test_oci ;;
    esac
  ) >&2 &
  if wait "$!"; then
    printf '%s\tPASS\t发布、两轮下载和内容校验通过\n' "$format" >> "$results"
  else
    rc=$?
    printf '%s\tFAIL\t%s (exit %s)\n' "$format" "$(cat "$work/$format/phase")" "$rc" >> "$results"
    exit_code=1
  fi
done
cat "$results"
exit "$exit_code"
