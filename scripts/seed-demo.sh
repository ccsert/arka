#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
  cat <<'USAGE'
用法：scripts/seed-demo.sh [--build] [--seed-only]
启动指定 Compose 项目的只读 Demo，幂等地注入示例数据。
首次部署请设置独立的 ARKA_BOOTSTRAP_ADMIN_PASSWORD（至少 16 字符）。
也可放入由操作员保管的 ARKA_DEMO_ENV_FILE，后续 seed 使用同一密码。
可设置 ARKA_DEMO_PORT、ARKA_DEMO_BIND、ARKA_DEMO_PUBLIC_URL、ARKA_DEMO_PROJECT、ARKA_IMAGE。
USAGE
}
build=false
seed_only=false
for arg in "$@"; do
  case $arg in
    --build) build=true ;;
    --seed-only) seed_only=true ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
root=$(cd "$(dirname "$0")/.." && pwd)
project=${ARKA_DEMO_PROJECT:-arka-demo}
compose=(docker compose -p "$project" -f "$root/docker-compose.demo.yml")
if [[ ${ARKA_DEMO_ENV_FILE:-} ]]; then compose+=(--env-file "$ARKA_DEMO_ENV_FILE"); fi
# Read effective settings, including an explicitly supplied env file.
if ! settings=$("${compose[@]}" config --format json | python3 -c '
import json, sys
env = json.load(sys.stdin)["services"]["arka"]["environment"]
password = env["ARKA_BOOTSTRAP_ADMIN_PASSWORD"]
if len(password) < 16 or password == "arka-demo-viewer":
    sys.exit(2)
print(env["ARKA_BASE_URL"])
'); then
  echo '请为 Demo 设置独立的 ARKA_BOOTSTRAP_ADMIN_PASSWORD（至少 16 字符）。' >&2
  exit 2
fi
if ! "$seed_only"; then
  if "$build"; then
    "${compose[@]}" up -d --build --wait --wait-timeout 150 demo
  else
    "${compose[@]}" up -d --no-build --wait --wait-timeout 150 demo
  fi
fi
"${compose[@]}" run --rm -T --no-deps seed
printf 'Demo 入口 %s\n' "$settings"
