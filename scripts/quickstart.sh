#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
用法：scripts/quickstart.sh [--build] [--verify] | --stop | --clean
  --build   从当前源码构建包含 Console 的 Arka 镜像
  --verify  创建 quickstart-raw，上传样本并逐字节校验下载结果
  --stop    停止本项目并保留数据卷
  --clean   删除本项目容器、网络及全部数据卷
可设置 ARKA_PORT、ARKA_IMAGE、ARKA_QUICKSTART_PROJECT、ARKA_BOOTSTRAP_ADMIN_USER/PASSWORD。
USAGE
}

build=false verify=false action=up
for arg in "$@"; do
  case "$arg" in
    --build) build=true ;;
    --verify) verify=true ;;
    --stop|--clean) action=${arg#--} ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
if [[ $action != up && $# != 1 ]]; then usage >&2; exit 2; fi
for tool in docker curl; do
  command -v "$tool" >/dev/null || { echo "缺少依赖 $tool" >&2; exit 1; }
done
docker compose version >/dev/null
docker info >/dev/null
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
project=${ARKA_QUICKSTART_PROJECT:-arka-quickstart}
compose=(docker compose -p "$project" -f "$root/docker-compose.quickstart.yml")
case "$action" in
  stop) exec "${compose[@]}" down ;;
  clean) exec "${compose[@]}" down --volumes ;;
esac

if "$build"; then
  export ARKA_IMAGE="${ARKA_IMAGE:-$project:local}"
  "${compose[@]}" build arka
else
  if ! "${compose[@]}" pull arka; then
    echo "请确认 ARKA_IMAGE 可拉取，或使用 scripts/quickstart.sh --build 从源码启动。" >&2
    exit 1
  fi
fi
# Compose persists the local development credential key under /data/config.
# Production serve and migrate must receive the same 32-byte ARKA_CREDENTIAL_KEY.
# Keep the selected image, including a just-built local tag.
"${compose[@]}" up -d --no-build --pull missing
base="http://127.0.0.1:${ARKA_PORT:-18080}"
if ! curl -fsS --retry 45 --retry-all-errors --retry-delay 1 --max-time 3 "$base/api/v1/health" >/dev/null; then
  "${compose[@]}" ps -a >&2
  exit 1
fi

admin=${ARKA_BOOTSTRAP_ADMIN_USER:-admin}
cat <<EOF
管理台  $base/login
公开门户  $base/public
初始账号  ${admin}（密码取自首次启动时的 ARKA_BOOTSTRAP_ADMIN_PASSWORD，本地体验默认 arka-admin-dev）

首次创建仓库及收发文件（curl 提示时输入密码）：
  curl -fu "$admin" -H 'Content-Type: application/json' -d '{"name":"quickstart-raw","format":"raw","type":"hosted"}' '$base/api/v1/repositories'
  printf 'Hello, Arka!\n' | curl -fu "$admin" -T - '$base/repository/quickstart-raw/hello.txt'
  curl -fu "$admin" '$base/repository/quickstart-raw/hello.txt'
EOF

if "$verify"; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  credentials="$admin:${ARKA_BOOTSTRAP_ADMIN_PASSWORD:-arka-admin-dev}"
  code=$(curl -sS --max-time 15 -u "$credentials" -o "$tmp/response" -w '%{http_code}' \
    -H 'Content-Type: application/json' -d '{"name":"quickstart-raw","format":"raw","type":"hosted"}' \
    "$base/api/v1/repositories")
  case "$code" in
    201) ;;
    409)
      # Check that the existing name belongs to a Raw Hosted repository.
      curl -fsS --max-time 15 -u "$credentials" "$base/api/v1/repositories?format=raw&type=hosted" >"$tmp/raw"
      grep -Eq '"name"[[:space:]]*:[[:space:]]*"quickstart-raw"' "$tmp/raw" ||
        { echo 'quickstart-raw 已被其他类型仓库占用' >&2; exit 1; } ;;
    *) cat "$tmp/response" >&2; echo "创建示例仓库失败 (HTTP $code)" >&2; exit 1 ;;
  esac
  file="$base/repository/quickstart-raw/hello.txt"
  printf 'Hello, Arka!\n' >"$tmp/source"
  curl -fsS --max-time 30 -u "$credentials" -T "$tmp/source" "$file" >/dev/null
  curl -fsS --max-time 30 -u "$credentials" "$file" -o "$tmp/download"
  cmp "$tmp/source" "$tmp/download"
  echo 'PASS  quickstart-raw/hello.txt 上传与下载字节一致。'
fi
