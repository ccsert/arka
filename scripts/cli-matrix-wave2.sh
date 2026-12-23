#!/usr/bin/env bash
# Test functions are dispatched by format. Quoted client programs expand inside their own shell.
# shellcheck disable=SC2329,SC2016
set -euo pipefail
umask 077

root=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=scripts/cli-matrix-formats.sh
source "$root/scripts/cli-matrix-formats.sh"
usage() {
  cat <<EOF
用法：$0 --base-url URL [--formats $wave2] [--docker-clients]
       [--report-json FILE] [--report-md FILE]
在专用测试实例创建临时 Hosted 仓库（匿名读取、认证上传），退出时删除仓库和短期 Token。
宿主需要 bash、curl、python3、jq。容器模式默认 host 网络，客户端必须能访问 ARKA_BASE_URL。
ARKA_MATRIX_USER/PASSWORD 为建仓账号。ARKA_MATRIX_DOCKER_NETWORK 可覆盖网络，
ARKA_MATRIX_IMAGE_<大写格式> 可指定已装客户端的镜像。未指定时，Helm 和 Conan 会优先
检查本地 ARKA_MATRIX_CLIENT_IMAGE（默认 arka-cli-matrix:local）内的客户端版本。
OHPM 还支持 ARKA_MATRIX_OHPM_HOME
指向已解包的官方 ohpm 目录（含 bin/pm-cli.js）。退出码 0=全过，1=失败，2=缺依赖或参数错误。
EOF
}
base='' selected=$wave2 docker_clients=false json='' md=''
while (($#)); do
  case "$1" in
    --base-url|--formats|--report-json|--report-md)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || { usage >&2; exit 2; }
      case "$1" in
        --base-url) base=${2%/} ;; --formats) selected=$2 ;;
        --report-json) json=$2 ;; --report-md) md=$2 ;;
      esac
      shift 2 ;;
    --docker-clients) docker_clients=true; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
if [[ ! $base =~ ^https?://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?$ ]] ||
   ! matrix_validate_formats "$wave2" "$selected"; then
  usage >&2
  exit 2
fi
IFS=, read -ra formats <<< "$selected"
for tool in curl python3 jq; do
  command -v "$tool" >/dev/null || { echo "缺少控制端依赖 $tool" >&2; exit 2; }
done

work=$(mktemp -d)
run_id="w2$(python3 -c 'import secrets; print(secrets.token_hex(5))')"
user=${ARKA_MATRIX_USER:-admin}
password=${ARKA_MATRIX_PASSWORD:-arka-admin-dev}
token=''
touch "$work/repos" "$work/rows"
api() { curl -fsS --max-time 45 -u "$user:$password" "$@"; }
post() { api -H 'Content-Type: application/json' --data-binary "$2" "$base/api/v1/$1"; }
# Invoked by EXIT, including after interrupts.
# shellcheck disable=SC2329
clean() {
  local rc=$? id
  trap - EXIT
  while IFS= read -r id; do
    api -X DELETE "$base/api/v1/repositories/$id" >/dev/null || { echo "删除测试仓库 $id 失败" >&2; rc=1; }
  done < "$work/repos"
  if [[ -s $work/token-id ]]; then
    api -X DELETE "$base/api/v1/tokens/$(cat "$work/token-id")" >/dev/null || { echo '撤销测试 Token 失败' >&2; rc=1; }
  fi
  rm -rf "$work" || rc=1
  exit "$rc"
}
trap clean EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
skip() { echo "$*" >&2; exit 77; }
missing_tool() { echo "$*" >&2; exit 78; }
phase() { echo "== $*" >&2; }
put() { curl --fail-with-body -sS --max-time 60 -H "Authorization: Bearer $token" -T "$1" "$url/$2"; }
get() { curl -fsSL --max-time 45 "$url/$1"; }

# Keep the same client home between steps in this case, never the operator's home.
client() {
  local prelude='export HOME="$PWD/home"; export PATH="$PWD/bin:$PATH"; '
  if "$docker_clients"; then
    docker run --rm --init -i --network "${ARKA_MATRIX_DOCKER_NETWORK:-host}" \
      --user "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
      "${mounts[@]+"${mounts[@]}"}" -e url -e token -e user -e run_id \
      --entrypoint sh "$image" -eu -c "$prelude$1"
  else
    RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.rustup}" sh -eu -c "$prelude$1"
  fi
}

prepare_client() {
  local var arch archive expected actual rc tool
  mounts=()
  case "$fmt" in
    go) image=golang:1.26.9-alpine; required=go ;;
    cargo) image=rust:1.85-slim-bookworm; required=cargo ;;
    helm) image=alpine:3.22; required=helm ;;
    nuget) image=mcr.microsoft.com/dotnet/sdk:8.0; required=dotnet ;;
    rubygems) image=ruby:3.4.4-alpine; required=gem ;;
    apt) image=debian:bookworm-slim; required='apt-get dpkg-deb dpkg' ;;
    rpm) image=fedora:43; required='dnf rpm' ;;
    conan) image=python:3.12; required=conan ;;
    alpine) image=alpine:3.22; required=apk ;;
    composer) image=composer:2; required=composer ;;
    pub) image=dart:stable; required=dart ;;
    ohpm) image=node:22-slim; required=ohpm ;;
  esac
  var="ARKA_MATRIX_IMAGE_$(printf %s "$fmt" | tr '[:lower:]' '[:upper:]')"
  image=${!var:-$image}
  if "$docker_clients"; then
    command -v docker >/dev/null || missing_tool '缺少 Docker'
    docker info >/dev/null || return 1
    # The core client image already includes the pinned Helm and Conan binaries.
    # Check the exact local image without credentials or network access. A
    # per-format image override always takes priority.
    if [[ -z ${!var:-} && ( $fmt == helm || $fmt == conan ) ]]; then
      local cached
      if cached=$(matrix_cached_tool_image "$fmt"); then
        image=$cached
        phase "复用已核对版本的 $fmt 客户端 $image"
      fi
    fi
    if ! docker image inspect "$image" >/dev/null 2>&1; then
      docker pull "$image"
    fi
    if [[ $fmt == helm ]] && ! client 'command -v helm' >/dev/null; then
      arch=$(client 'uname -m')
      case "$arch" in aarch64|arm64) arch=arm64 ;; x86_64) arch=amd64 ;; *) missing_tool "Helm 未配置架构 $arch" ;; esac
      archive="helm-v3.19.0-linux-$arch.tar.gz"
      curl -fsSL --max-time 90 "https://get.helm.sh/$archive" -o helm.tgz || missing_tool 'Helm 官方归档不可用'
      expected=$(curl -fsSL --max-time 30 "https://get.helm.sh/$archive.sha256sum") || missing_tool 'Helm 校验文件不可用'
      actual=$(python3 -c 'import hashlib; print(hashlib.sha256(open("helm.tgz","rb").read()).hexdigest())')
      [[ $actual == "${expected%% *}" ]] || { echo 'Helm 归档 SHA-256 不符' >&2; exit 1; }
      tar -xzOf helm.tgz "linux-$arch/helm" >bin/helm
      chmod +x bin/helm
    elif [[ $fmt == conan ]] && ! client 'command -v conan' >/dev/null; then
      client 'python -m venv venv && venv/bin/python -m pip -q install conan==2.22.2 && ln -s ../venv/bin/conan bin/conan' || missing_tool 'Conan 2 工具安装失败'
    elif [[ $fmt == ohpm && -n ${ARKA_MATRIX_OHPM_HOME:-} ]]; then
      [[ -f $ARKA_MATRIX_OHPM_HOME/bin/pm-cli.js ]] || missing_tool 'OHPM 工具目录缺少 bin/pm-cli.js'
      mounts=(-v "$ARKA_MATRIX_OHPM_HOME:/opt/ohpm:ro")
      printf '#!/bin/sh\nexec node /opt/ohpm/bin/pm-cli.js "$@"\n' >bin/ohpm
      chmod +x bin/ohpm
    fi
  fi
  for tool in $required; do
    rc=0
    client "command -v $tool || exit 127" >/dev/null || rc=$?
    if ((rc == 127)); then missing_tool "缺少 $tool 客户端"; fi
    if ((rc)); then return "$rc"; fi
  done
  case "$fmt" in
    go) client 'go version' ;; helm) client 'helm version --short' ;;
    *) client "${required%% *} --version" ;;
  esac
}

test_go() {
  printf 'module example.org/wave\n\ngo 1.20\n' >go.mod
  printf '{"Version":"v1.0.0","Time":"2025-01-01T00:00:00Z"}\n' >go.info
  printf 'package wave\nconst Value = "%s"\n' "$run_id" >wave.go
  python3 - <<'PY'
import zipfile
with zipfile.ZipFile("go.zip", "w") as z:
    for name in ("go.mod", "wave.go"):
        z.write(name, "example.org/wave@v1.0.0/" + name)
PY
  for ext in info mod zip; do put "go.$ext" "example.org/wave/@v/v1.0.0.$ext"; done
  phase 'go mod download 与冷缓存文件比对'
  client 'export GOPROXY="$url" GONOPROXY=none GOSUMDB=off GOWORK=off GOENV=off GOTOOLCHAIN=local GOFLAGS=-modcacherw GOMODCACHE="$PWD/cache"
    mkdir consumer; cd consumer; go mod init example.org/consumer
    go mod download -json example.org/wave@v1.0.0 >../result.json
    test "$(go list -m -versions example.org/wave)" = "example.org/wave v1.0.0"'
  jq -e '.Version=="v1.0.0" and (.Sum|startswith("h1:")) and (.GoModSum|startswith("h1:"))' result.json >/dev/null
  # Go reserializes .info when it writes the module cache.
  jq -es '.[0] == .[1]' go.info cache/cache/download/example.org/wave/@v/v1.0.0.info >/dev/null
  for ext in mod zip; do cmp "go.$ext" "cache/cache/download/example.org/wave/@v/v1.0.0.$ext"; done
  cmp wave.go cache/example.org/wave@v1.0.0/wave.go
}

test_cargo() {
  mkdir -p producer/src consumer/src .cargo
  printf '[registries.arka]\nindex="sparse+%s/"\ncredential-provider="cargo:token"\n' "$url" >.cargo/config.toml
  printf '[package]\nname="arka-wave"\nversion="1.0.0"\nedition="2021"\nlicense="MIT"\ndescription="matrix crate"\n' >producer/Cargo.toml
  printf 'pub const VALUE: &str = "%s";\n' "$run_id" >producer/src/lib.rs
  printf '[package]\nname="consumer"\nversion="1.0.0"\nedition="2021"\n[dependencies]\narka-wave={version="=1.0.0",registry="arka"}\n' >consumer/Cargo.toml
  printf 'fn main() { assert_eq!(arka_wave::VALUE, "%s"); }\n' "$run_id" >consumer/src/main.rs
  phase 'cargo publish → 冷缓存构建运行 → cargo yank'
  client 'export CARGO_REGISTRIES_ARKA_TOKEN="$token" CARGO_HOME="$PWD/producer-cache"
    (cd producer && cargo publish --registry arka --allow-dirty)
    export CARGO_HOME="$PWD/consumer-cache"
    (cd consumer && cargo fetch && cargo run --quiet --offline --locked)
    cargo yank --registry arka --version 1.0.0 arka-wave'
  get ar/ka/arka-wave | jq -es 'any(.[]; .vers=="1.0.0" and .yanked==true)' >/dev/null
}

test_helm() {
  mkdir chart pulled
  printf 'apiVersion: v2\nname: arka-wave\nversion: 1.0.0\ndescription: %s\n' "$run_id" >chart/Chart.yaml
  client 'helm package chart'
  curl --fail-with-body -sS --max-time 60 -H "Authorization: Bearer $token" -F 'chart=@arka-wave-1.0.0.tgz' "$url/api/charts"
  client 'helm repo add wave "$url" && helm repo update wave && helm pull wave/arka-wave --version 1.0.0 --destination pulled'
  cmp arka-wave-1.0.0.tgz pulled/arka-wave-1.0.0.tgz
}

test_nuget() {
  mkdir producer consumer
  printf '<configuration><packageSources><clear/><add key="arka" value="%s/v3/index.json" allowInsecureConnections="true"/></packageSources></configuration>\n' "$url" >NuGet.Config
  printf '<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework><PackageId>Arka.Wave</PackageId><Version>1.0.0</Version></PropertyGroup><ItemGroup><None Update="sample.txt" Pack="true" PackagePath="content/sample.txt"/></ItemGroup></Project>\n' >producer/Package.csproj
  printf '%s\n' "$run_id" >producer/sample.txt
  printf '<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Arka.Wave" Version="[1.0.0]"/></ItemGroup></Project>\n' >consumer/Consumer.csproj
  client 'export DOTNET_CLI_TELEMETRY_OPTOUT=1 NUGET_PACKAGES="$PWD/cache"
    # This disposable home contains no legacy NuGet cache to migrate.
    mkdir -p "$HOME/.local/share/NuGet/Migrations"; touch "$HOME/.local/share/NuGet/Migrations/1"
    dotnet pack producer/Package.csproj -o dist -p:NuGetAudit=false'
  local push_rc=0
  client 'dotnet nuget push dist/Arka.Wave.1.0.0.nupkg --source arka --api-key "$token"' || push_rc=$?
  if ((push_rc)); then
    phase '原生 push 失败；分别检查带尾斜杠的发布响应和规范路径写入后的 restore'
    curl -sS --max-time 30 -w 'HTTP %{http_code}\n' -X PUT -H "X-NuGet-ApiKey: $token" -F 'package=@dist/Arka.Wave.1.0.0.nupkg' "$url/api/v2/package/"
    put dist/Arka.Wave.1.0.0.nupkg api/v2/package
  fi
  client 'export NUGET_PACKAGES="$PWD/cache"; dotnet restore consumer/Consumer.csproj --configfile NuGet.Config --no-cache -p:NuGetAudit=false'
  cmp dist/Arka.Wave.1.0.0.nupkg cache/arka.wave/1.0.0/arka.wave.1.0.0.nupkg
  cmp producer/sample.txt cache/arka.wave/1.0.0/content/sample.txt
  if ((push_rc)); then echo 'restore 与 nupkg 字节校验通过；原生 push 失败' >&2; return "$push_rc"; fi
}

test_rubygems() {
  printf '%s\n' "$run_id" >sample.txt
  cat >wave.gemspec <<'RUBY'
Gem::Specification.new do |s|
  s.name = "arka-wave"
  s.version = "1.0.0"
  s.summary = "Arka matrix fixture"
  s.authors = ["Arka"]
  s.files = ["sample.txt"]
end
RUBY
  client 'gem build wave.gemspec
    mkdir -p "$HOME/.gem"; printf -- "---\n:wave: %s\n" "$token" >"$HOME/.gem/credentials"; chmod 600 "$HOME/.gem/credentials"
    GEM_HOST_API_KEY="$token" gem push --key wave --host "$url" arka-wave-1.0.0.gem
    mkdir pulled; cd pulled
    gem fetch arka-wave --version 1.0.0 --clear-sources --source "$url/"'
  cmp arka-wave-1.0.0.gem pulled/arka-wave-1.0.0.gem
}

test_apt() {
  mkdir -p deb/DEBIAN lists/partial archives/partial downloaded
  local arch
  arch=$(client 'dpkg --print-architecture')
  printf 'Package: arka-wave\nVersion: 1.0.0\nArchitecture: %s\nMaintainer: Arka <ci@example.org>\nDescription: matrix %s\n' "$arch" "$run_id" >deb/DEBIAN/control
  client 'chmod 755 deb/DEBIAN; dpkg-deb --root-owner-group -Zgzip --build deb arka-wave.deb'
  put arka-wave.deb arka-wave.deb
  printf 'deb [trusted=yes arch=%s] %s stable main\n' "$arch" "$url" >sources.list
  client 'base="$PWD"; cd downloaded
    apt_wave() { apt-get -o Dir::Etc::sourcelist="$base/sources.list" -o Dir::Etc::sourceparts=- -o Dir::State::lists="$base/lists" -o Dir::Cache="$base/archives" -o Dir::Cache::pkgcache="" -o Dir::Cache::srcpkgcache="" -o APT::Get::List-Cleanup=0 "$@"; }
    apt_wave -o APT::Update::Error-Mode=any update && apt_wave download arka-wave=1.0.0'
  cmp arka-wave.deb downloaded/arka-wave_1.0.0_"$arch".deb
}

test_rpm() {
  local pkg=arka-migration-agent-1.0.0-1.noarch.rpm
  cp "$root/internal/e2e/testdata/$pkg" .
  put "$pkg" "$pkg"
  mkdir -p repos pulled
  printf '[wave]\nname=Arka matrix\nbaseurl=%s\nenabled=1\ngpgcheck=0\nrepo_gpgcheck=0\n' "$url" >repos/wave.repo
  client 'dnf_wave() { dnf --setopt=reposdir="$PWD/repos" --setopt=cachedir="$PWD/cache" --setopt=logdir="$PWD/log" --setopt=persistdir="$PWD/state" "$@"; }
    dnf_wave makecache && dnf_wave download --destdir="$PWD/pulled" arka-migration-agent-1.0.0-1.noarch
    rpm -qp --qf "%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}\n" pulled/*.rpm'
  cmp "$pkg" "pulled/$pkg"
}

test_conan() {
  cat >conanfile.py <<'PY'
from pathlib import Path
from conan import ConanFile

class MatrixPackage(ConanFile):
    name = "arka_wave"
    version = "1.0.0"
    exports_sources = "sample.txt"
    def package(self):
        data = (Path(self.source_folder) / "sample.txt").read_bytes()
        (Path(self.package_folder) / "sample.txt").write_bytes(data)
PY
  printf '%s\n' "$run_id" >sample.txt
  client 'export CONAN_NON_INTERACTIVE=1 CONAN_PASSWORD_WAVE="$token" CONAN_HOME="$PWD/producer"
    case "$(uname -s)" in Darwin) os=Macos ;; *) os=Linux ;; esac
    mkdir -p "$CONAN_HOME/profiles"; printf "[settings]\nos=%s\nbuild_type=Release\n" "$os" >"$CONAN_HOME/profiles/default"
    conan create . --no-remote
    conan remote add wave "$url"; conan remote login wave "$user"
    conan upload arka_wave/1.0.0 --remote wave --confirm
    conan list "arka_wave/1.0.0#*:*#*" --format=json >reference.json
    export CONAN_HOME="$PWD/consumer"
    conan remote add wave "$url"; conan remote login wave "$user"'
  local rrev pkgid prev search_rc=0
  rrev=$(jq -er '."Local Cache"."arka_wave/1.0.0".revisions|keys[0]' reference.json)
  pkgid=$(jq -er --arg r "$rrev" '."Local Cache"."arka_wave/1.0.0".revisions[$r].packages|keys[0]' reference.json)
  prev=$(jq -er --arg r "$rrev" --arg p "$pkgid" '."Local Cache"."arka_wave/1.0.0".revisions[$r].packages[$p].revisions|keys[0]' reference.json)
  printf 'arka_wave/1.0.0#%s:%s#%s\n' "$rrev" "$pkgid" "$prev" >ref
  client 'export CONAN_HOME="$PWD/consumer"; conan download arka_wave/1.0.0 --remote wave' || search_rc=$?
  if ((search_rc)); then
    phase '常规 download 失败；检查 recipe revision 搜索响应和完整引用下载'
    curl -sS --max-time 30 -w 'HTTP %{http_code}\n' -u "$user:$token" "$url/v2/conans/arka_wave/1.0.0/_/_/revisions/$rrev/search"
    client 'export CONAN_HOME="$PWD/consumer"; conan download "$(cat ref)" --remote wave'
  fi
  client 'export CONAN_HOME="$PWD/consumer"; cat "$(conan cache path "$(cat ref)")/sample.txt" >downloaded'
  cmp sample.txt downloaded
  if ((search_rc)); then echo '完整引用下载及内容校验通过；常规 download 失败' >&2; return "$search_rc"; fi
}

test_alpine() {
  mkdir seed pulled
  # Seed with a signed, architecture-specific distribution APK. Only this step uses the distribution mirror.
  client 'apk fetch --no-cache --repositories-file /dev/null --repository https://dl-cdn.alpinelinux.org/alpine/v3.22/main --output seed musl' || skip '无法从 Alpine 官方源准备签名 APK 样本'
  local files=(seed/*.apk) filename arch
  filename=${files[0]##*/}
  arch=$(client 'apk --print-arch')
  put "seed/$filename" "v3.22/main/$arch/$filename"
  printf '%s/v3.22/main\n' "$url" >repositories
  client 'mkdir -p root/etc/apk root/var/cache/apk
    cp repositories root/etc/apk/repositories
    apk --root "$PWD/root" --arch "$(apk --print-arch)" --initdb --no-network add
    apk --root "$PWD/root" --arch "$(apk --print-arch)" --allow-untrusted update
    apk --root "$PWD/root" --arch "$(apk --print-arch)" --allow-untrusted fetch --output "$PWD/pulled" musl'
  cmp "seed/$filename" "pulled/$filename"
}

test_composer() {
  printf '%s\n' "$run_id" >sample.txt
  printf '{"name":"arka/wave","version":"1.0.0","type":"library"}\n' >composer.json
  python3 -m zipfile -c wave.zip composer.json sample.txt
  put wave.zip dists/arka/wave/1.0.0.zip
  get packages.json | jq -e '."metadata-url" | contains("/p2/")' >/dev/null
  get p2/arka/wave.json | jq -e '.packages["arka/wave"]|any(.version=="1.0.0")' >/dev/null
  mkdir consumer
  jq -n --arg url "$url" '{repositories:[{type:"composer",url:$url},{"packagist.org":false}],require:{"arka/wave":"1.0.0"},config:{"secure-http":($url|startswith("https://"))}}' >consumer/composer.json
  client 'cd consumer && composer install --prefer-dist --no-interaction --no-plugins --no-scripts'
  cmp sample.txt consumer/vendor/arka/wave/sample.txt
  jq -e --arg url "$url/" '.packages|any(.name=="arka/wave" and (.dist.url|startswith($url)))' consumer/composer.lock >/dev/null
}

test_pub() {
  mkdir -p producer/lib consumer/bin
  printf 'name: arka_wave\nversion: 1.0.0\nenvironment:\n  sdk: ">=3.0.0 <4.0.0"\n' >producer/pubspec.yaml
  printf "const sample = '%s';\n" "$run_id" >producer/lib/wave.dart
  tar -czf wave.tar.gz -C producer pubspec.yaml lib
  put wave.tar.gz packages/arka_wave/versions/1.0.0.tar.gz
  printf 'name: consumer\nenvironment:\n  sdk: ">=3.0.0 <4.0.0"\ndependencies:\n  arka_wave: 1.0.0\n' >consumer/pubspec.yaml
  printf "import 'package:arka_wave/wave.dart';\nvoid main() { print(sample); }\n" >consumer/bin/check.dart
  client 'export PUB_HOSTED_URL="$url" PUB_CACHE="$PWD/cache" DART_SUPPRESS_ANALYTICS=true
    cd consumer; dart pub get; dart run bin/check.dart >../downloaded'
  printf '%s\n' "$run_id" | cmp - downloaded
}

test_ohpm() {
  mkdir -p package consumer
  printf '{"name":"arka-wave","version":"1.0.0","main":"Index.ets","description":"Arka matrix"}\n' >package/oh-package.json5
  printf 'export const sample = "%s";\n' "$run_id" >package/Index.ets
  tar -czf arka-wave-1.0.0.har package
  put arka-wave-1.0.0.har arka-wave/-/arka-wave-1.0.0.har
  get arka-wave >metadata.json
  jq -e --arg url "$url/arka-wave/-/arka-wave-1.0.0.har" '.versions["1.0.0"].dist.tarball==$url' metadata.json >/dev/null
  get arka-wave/-/arka-wave-1.0.0.har | cmp arka-wave-1.0.0.har -
  phase 'HAR 与 packument HTTP 校验通过，开始官方 OHPM CLI 安装'
  prepare_client
  printf '{"name":"consumer","version":"1.0.0"}\n' >consumer/oh-package.json5
  local install_rc=0
  client 'cd consumer; ohpm install arka-wave@1.0.0 --registry "$url/" --retry_times 0 --fetch_timeout 15000' || install_rc=$?
  if ((install_rc)); then
    phase 'OHPM 拒绝元数据；回读客户端所见的 packument'
    curl -isS --max-time 30 -w '\n' "$url/arka-wave"
    echo 'HAR 与 packument 的 HTTP 校验通过；官方 ohpm install 失败' >&2
    return "$install_rc"
  fi
  cmp package/Index.ets consumer/oh_modules/arka-wave/Index.ets
}

run_case() {
  export url="$base/repository/$run_id-$fmt" user run_id token
  mkdir -p "$work/$fmt/bin" "$work/$fmt/home"
  cd "$work/$fmt"
  if [[ $fmt != ohpm ]]; then prepare_client; fi
  phase "创建 $fmt Hosted 仓库"
  post repositories "$(jq -nc --arg name "$run_id-$fmt" --arg fmt "$fmt" '{name:$name,format:$fmt,type:"hosted",anonymousRead:true}')" | jq -er '.id' >>"$work/repos"
  "test_$fmt"
}
if post tokens "$(jq -nc --arg n "$run_id" '{name:$n,expiresInDays:1}')" >"$work/token" &&
    jq -er '.token.id' "$work/token" >"$work/token-id"; then
  token=$(jq -er '.plaintext' "$work/token")
fi
result=0
printf 'FORMAT\tSTATUS\tREASON\n'
for fmt in "${formats[@]}"; do
  log="$work/$fmt.log"
  rc=0
  if [[ -z $token ]]; then
    echo "无法在 $base/api/v1/tokens 创建测试 Token，请检查实例和管理员凭据" >"$log"
    rc=1
  else
    # A separate errexit shell must finish every assertion before a row can pass.
    (run_case) >"$log" 2>&1 &
    wait "$!" || rc=$?
  fi
  case $rc in
    0) status=PASS; reason='发布、真实客户端读取和内容校验通过' ;;
    77) status=SKIPPED; reason=$(tail -1 "$log"); [[ $result == 1 ]] || result=2 ;;
    78|127) status=MISSING_TOOL; reason=$(tail -1 "$log"); [[ $result == 1 ]] || result=2 ;;
    *) status=FAIL; reason="exit $rc"; result=1 ;;
  esac
  # Redact credentials before writing any client diagnostics to reports or stderr.
  TOKEN_TO_REDACT="$token" python3 - "$log" "$status" "$fmt" "$reason" >>"$work/rows" <<'PY'
import json, os, pathlib, re, sys
path, status, fmt, reason = sys.argv[1:]
log = re.sub(r"\x1b\[[0-9;]*m", "", pathlib.Path(path).read_text(errors="replace"))
token = os.environ["TOKEN_TO_REDACT"]
if token:
    log, reason = log.replace(token, "[redacted]"), reason.replace(token, "[redacted]")
print(f"[{fmt}]\n{log}", file=sys.stderr)
if status != "PASS":
    reason = log.strip().splitlines()[-1] if log.strip() else reason
row = dict(format=fmt, status=status, reason=reason)
if status != "PASS":
    row["diagnostics"] = log.strip()
print(json.dumps(row, ensure_ascii=False))
PY
  printf '%s\t%s\t%s\n' "$fmt" "$status" "$(tail -1 "$work/rows" | jq -r '.reason|split("\n")|last')"
done
python3 - "$work/rows" "$base" "$docker_clients" "$json" "$md" <<'PY'
import datetime, html, json, pathlib, sys
rows_path, base, docker, json_path, md_path = sys.argv[1:]
rows = [json.loads(line) for line in pathlib.Path(rows_path).read_text().splitlines()]
report = dict(baseUrl=base, timestamp=datetime.datetime.now(datetime.timezone.utc).isoformat(),
              mode="docker" if docker == "true" else "host", results=rows)
if json_path:
    pathlib.Path(json_path).write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
if md_path:
    lines = [f"# Arka CLI 矩阵（{report['mode']}）", "", base, "", "| 格式 | 状态 | 证据 |", "|---|---|---|"]
    for row in rows:
        reason = html.escape(row["reason"]).replace("|", "&#124;").replace("\n", "<br>")
        lines.append(f"| {row['format']} | {row['status']} | {reason} |")
    for row in rows:
        if row.get("diagnostics"):
            lines += ["", f"## {row['format']}", "", "<pre>" + html.escape(row["diagnostics"]) + "</pre>"]
    pathlib.Path(md_path).write_text("\n".join(lines) + "\n")
PY
exit "$result"
