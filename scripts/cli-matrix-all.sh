#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
  cat <<'USAGE'
用法：scripts/cli-matrix-all.sh [--wave core|wave2|wave3|all]
       [--formats name[,name...]] [--report-dir DIR] [--report-json FILE] [--report-md FILE]
每轮启动独立 PostgreSQL/RustFS Quickstart，构建当前检出或使用 ARKA_MATRIX_SERVER_IMAGE。
--formats 用于指定单个 Wave 内的格式。报告目录保留 summary.md、summary.json 及逐轮输出。
Wave 2 的 OHPM 需要 ARKA_MATRIX_OHPM_HOME 指向已解包的官方 CLI。
Markdown 也会追加到 GITHUB_STEP_SUMMARY。全量入口要求每一项通过（含工具齐备）。
退出码 0=全过，1=矩阵未通过，2=参数错误。
USAGE
}

root=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=scripts/cli-matrix-formats.sh
source "$root/scripts/cli-matrix-formats.sh"
wave=all
selection=''
report='' report_json='' report_md=''
while (($#)); do
  case $1 in
    --wave|--formats|--report-dir|--report-json|--report-md)
      [[ ${2:-} && $2 != --* ]] || { usage >&2; exit 2; }
      case $1 in
        --wave) wave=$2 ;;
        --formats) selection=$2 ;;
        --report-dir) report=$2 ;;
        --report-json) report_json=$2 ;;
        --report-md) report_md=$2 ;;
      esac
      shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
case $wave in
  core|wave2|wave3) waves=("$wave") ;;
  all) waves=(core wave2 wave3) ;;
  *) usage >&2; exit 2 ;;
esac
if [[ $selection ]] && { [[ $wave == all ]] || ! matrix_validate_formats "${!wave}" "$selection"; }; then
  usage >&2
  exit 2
fi

command -v python3 >/dev/null || { echo 'Required reporting tool missing: python3' >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
report=${report:-$work/report}
mkdir -p "$report"
report=$(cd "$report" && pwd)
report_json=${report_json:-$report/summary.json}
report_md=${report_md:-$report/summary.md}

setup_error=''
for tool in docker jq curl openssl; do
  if ! command -v "$tool" >/dev/null; then setup_error="缺少控制端依赖 $tool"; break; fi
done
if [[ ! $setup_error ]] && ! docker compose version >/dev/null; then setup_error='Docker Compose 不可用'; fi

run_wave() {
  # EXIT cleanup is scoped to this wave so a failed setup cannot leave the stack running.
  current=$1 selected=$2 matrix_pid='' discovery=''
  project="arka-${current}-$(openssl rand -hex 6)"
  port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
  [[ $port != 8080 && $port != 5439 ]] || return 1
  host="http://127.0.0.1:$port"
  origin=$host
  [[ $current != wave3 ]] || origin=https://matrix.test
  export ARKA_PORT=$port
  export ARKA_IMAGE=${ARKA_MATRIX_SERVER_IMAGE:-$project:local}
  export ARKA_BOOTSTRAP_ADMIN_USER=admin ARKA_MATRIX_USER=admin
  ARKA_BOOTSTRAP_ADMIN_PASSWORD=$(openssl rand -hex 24)
  export ARKA_BOOTSTRAP_ADMIN_PASSWORD ARKA_MATRIX_PASSWORD=$ARKA_BOOTSTRAP_ADMIN_PASSWORD

  stack="$work/$current"
  mkdir "$stack"
  config="$stack/compose.json"
  compose=(docker compose -p "$project" -f "$root/docker-compose.quickstart.yml" -f "$config")
  # shellcheck disable=SC2329
  cleanup_wave() {
    local rc=$? remaining
    trap - EXIT
    if ((rc)); then "${compose[@]}" logs --no-color --tail=35 arka >&2 || true; fi
    while IFS= read -r client_container; do
      [[ ! $client_container ]] || docker rm -f "$client_container" >&2 || rc=1
    done < <(docker ps -aq --filter "label=com.ccsert.arka.matrix=$project")
    "${compose[@]}" down -v --remove-orphans >&2 || rc=1
    remaining=$(docker ps -aq --filter "label=com.docker.compose.project=$project" &&
      docker volume ls -q --filter "label=com.docker.compose.project=$project" &&
      docker network ls -q --filter "label=com.docker.compose.project=$project" &&
      docker ps -aq --filter "label=com.ccsert.arka.matrix=$project") || rc=1
    if [[ $remaining ]]; then printf '隔离项目 %s 仍有资源：%s\n' "$project" "$remaining" >&2; rc=1; fi
    if [[ ! ${ARKA_MATRIX_SERVER_IMAGE:-} ]] && docker image inspect "$ARKA_IMAGE" >/dev/null 2>&1; then
      docker image rm "$ARKA_IMAGE" >&2 || rc=1
    fi
    if [[ $current == wave3 ]]; then
      for client_image in clients pod hex swift; do
        if docker image inspect "$project-$client_image:local" >/dev/null 2>&1; then
          docker image rm "$project-$client_image:local" >&2 || rc=1
        fi
      done
    fi
    printf 'Compose 项目 %s，宿主端口 %s，容器/卷/网络残留：%s\n' "$project" "$port" "${remaining:-无}" >&2
    exit "$rc"
  }
  if [[ $current == wave3 ]]; then
    cat >"$stack/tls.cnf" <<'TLS'
[req]
distinguished_name=dn
prompt=no
[dn]
CN=Arka matrix test CA
[ca]
basicConstraints=critical,CA:TRUE
keyUsage=critical,keyCertSign,cRLSign
subjectKeyIdentifier=hash
[server]
subjectAltName=DNS:matrix.test
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
TLS
    openssl req -x509 -newkey rsa:2048 -nodes -days 2 -config "$stack/tls.cnf" -extensions ca \
      -keyout "$stack/ca.key" -out "$stack/ca.crt" 2>/dev/null
    openssl req -new -newkey rsa:2048 -nodes -subj /CN=matrix.test \
      -keyout "$stack/tls.key" -out "$stack/tls.csr" 2>/dev/null
    openssl x509 -req -in "$stack/tls.csr" -CA "$stack/ca.crt" -CAkey "$stack/ca.key" -CAcreateserial \
      -days 2 -extfile "$stack/tls.cnf" -extensions server -out "$stack/tls.crt" 2>/dev/null
    chmod 644 "$stack/ca.crt"
    discovery='location = /.well-known/terraform.json {
        proxy_pass http://arka:8080/repository/terraform-group/.well-known/terraform.json;
      }'
  fi
  cat >"$stack/default.conf" <<NGINX
map \$http_authorization \$matrix_auth {
  default other;
  "" none;
  ~^Bearer bearer;
  ~^Basic basic;
  ~^Token token;
}
log_format matrix '\$request_method \$uri \$status upstream=\$upstream_status auth=\$matrix_auth';
server {
  listen $port;
  $(if [[ $current == wave3 ]]; then
    printf '%s\n' 'listen 443 ssl;' 'ssl_certificate /matrix/tls.crt;' 'ssl_certificate_key /matrix/tls.key;'
  fi)
  access_log /dev/stdout matrix;
  client_max_body_size 32m;
  proxy_set_header Host \$http_host;
  proxy_set_header X-Forwarded-Proto \$scheme;
  $discovery
  location / { proxy_pass http://arka:8080; }
}
NGINX
  python3 - "$origin" "$stack" >"$config" <<'PY'
import json, sys
origin, directory = sys.argv[1:]
arka = {"environment": {"ARKA_BASE_URL": origin}}
if origin.startswith("https:"):
    arka["environment"]["ARKA_TLS_CA_CERTIFICATES"] = "/matrix-ca.crt"
    arka["volumes"] = [f"{directory}/ca.crt:/matrix-ca.crt:ro"]
gateway = {
    "image": "nginx:1.30.3-alpine3.23",
    "depends_on": {"arka": {"condition": "service_healthy"}},
    "volumes": [f"{directory}:/matrix:ro", f"{directory}/default.conf:/etc/nginx/conf.d/default.conf:ro"],
    "networks": {"default": {"aliases": ["matrix.test"]}},
}
json.dump({"services": {"arka": arka, "gateway": gateway}}, sys.stdout)
PY
  trap cleanup_wave EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  if [[ ${ARKA_MATRIX_SERVER_IMAGE:-} ]]; then
    "${compose[@]}" up -d --no-build --wait --wait-timeout 150 arka gateway >&2 || exit 1
  else
    "${compose[@]}" up -d --build --wait --wait-timeout 150 arka gateway >&2 || exit 1
  fi
  gateway=$("${compose[@]}" ps -q gateway)
  curl -fsS --max-time 10 "$host/api/v1/ready" >&2 || exit 1
  printf '\nCompose 项目 %s，管理入口 %s，客户端入口 %s\n' "$project" "$host" "$origin" >&2
  export ARKA_MATRIX_DOCKER_NETWORK="container:$gateway"
  (
    case $current in
      core) exec "$root/scripts/cli-matrix-core.sh" --base-url "$host" --docker-clients --formats "$selected" ;;
      wave2) exec "$root/scripts/cli-matrix-wave2.sh" --base-url "$host" --docker-clients --formats "$selected" \
          --report-json "$report/wave2.json" --report-md "$report/wave2.md" ;;
      wave3) exec "$root/scripts/cli-matrix-wave3.sh" --fixture "$host" "$origin" "$stack/ca.crt" \
          "$gateway" "$project" "$selected" "$report/wave3.json" ;;
    esac
  ) &
  matrix_pid=$!
  trap 'kill -TERM "$matrix_pid" 2>/dev/null || true; wait "$matrix_pid" || true; exit 130' INT
  trap 'kill -TERM "$matrix_pid" 2>/dev/null || true; wait "$matrix_pid" || true; exit 143' TERM
  wait "$matrix_pid"
  exit 0
}

result=0
report_waves=()
for current in "${waves[@]}"; do
  formats=${selection:-${!current}}
  report_waves+=(--wave "$current=$formats")
  rc=0
  tsv="$report/$current.tsv"
  log="$report/$current.log"
  if [[ $setup_error ]]; then
    printf '%s\n' "$setup_error" >"$log"
    IFS=, read -ra expected <<<"$formats"
    for format in "${expected[@]}"; do
      printf '%s\tMISSING_TOOL\t%s\n' "$format" "$setup_error"
    done >"$tsv"
    rc=1
  else
    # A separate Bash execution context preserves errexit in setup and test cases.
    run_wave "$current" "$formats" >"$tsv" 2>"$log" &
    wave_pid=$!
    trap 'kill -TERM "$wave_pid" 2>/dev/null || true; wait "$wave_pid" || true; exit 130' INT
    trap 'kill -TERM "$wave_pid" 2>/dev/null || true; wait "$wave_pid" || true; exit 143' TERM
    wait "$wave_pid" || rc=$?
  fi
  cat "$log" >&2
  if ((rc)); then
    report_waves+=(--failed-wave "$current")
    result=1
  fi
done
name='Full 26-Format Matrix'
if [[ $wave != all ]]; then name="Format shard ($wave)"; fi
python3 "$root/scripts/cli-matrix-report.py" --name "$name" --rows-dir "$report" \
  "${report_waves[@]}" --report-json "$report_json" --report-md "$report_md" --require-complete || result=1
exit "$result"
