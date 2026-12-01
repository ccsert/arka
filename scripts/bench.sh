#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

child_pid=
signal_status=0
forward_signal() {
  signal_status="$1"
  if [[ -n "$child_pid" ]]; then
    # Bash may start asynchronous children with SIGINT ignored. TERM cancels both binaries.
    kill -TERM "$child_pid" 2>/dev/null || true
  fi
}
trap 'forward_signal 130' INT
trap 'forward_signal 143' TERM

run_child() {
  local status=0
  if (( signal_status != 0 )); then
    return "$signal_status"
  fi
  "$@" &
  child_pid=$!
  # A signal may arrive between starting the child and recording its PID.
  if (( signal_status != 0 )); then
    forward_signal "$signal_status"
  fi
  wait "$child_pid" || status=$?
  if (( signal_status != 0 )); then
    trap '' INT TERM
    wait "$child_pid" || true
    status=$signal_status
  fi
  child_pid=
  return "$status"
}

case "${1:-}" in
  mixed-upload|hot-index)
    scenario="$1"
    shift
    scratch="$(mktemp -d)"
    trap 'rm -rf -- "$scratch"' EXIT
    run_child go build -o "$scratch/httpbench" ./scripts/perf/httpbench
    run_child "$scratch/httpbench" --scenario "$scenario" "$@"
    exit
    ;;
  -h|--help)
    cat <<'HELP'
Usage:
  scripts/bench.sh [--json]            Live 1 KiB PostgreSQL and S3 workload
  scripts/bench.sh mixed-upload --help
  scripts/bench.sh hot-index --help
The HTTP workloads always emit JSON. See docs/PERFORMANCE.md for examples.
HELP
    exit 0
    ;;
  "") mode=markdown ;;
  --json) mode=json; shift ;;
  *) echo 'Usage: scripts/bench.sh --help' >&2; exit 2 ;;
esac
if [[ "$#" != 0 ]]; then
  echo 'Usage: scripts/bench.sh --help' >&2
  exit 2
fi

export ARKA_E2E_DATABASE_URL="${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable}"
export ARKA_TEST_S3_ENDPOINT="${ARKA_TEST_S3_ENDPOINT:-http://127.0.0.1:9000}"

bench_time="${ARKA_BENCH_TIME:-2s}"
storage="s3"
if [[ -n "${ARKA_BENCH_STORAGE_BACKEND:-}" ]]; then
  storage="s3/${ARKA_BENCH_STORAGE_BACKEND}"
fi
ldflags="$(make --no-print-directory -s version-ldflags)"
scratch="$(mktemp -d)"
trap 'rm -rf -- "$scratch"' EXIT
python3 -B scripts/perf/scale_report.py capture "$ldflags" "$bench_time" "$storage" > "$scratch/metadata.json"

# Run the test binary directly so signals reach the load generator rather than the go tool.
run_child go test -c -ldflags "$ldflags" -o "$scratch/scale.test" ./internal/e2e
status=0
cd "$repo_root/internal/e2e"
run_child "$scratch/scale.test" -test.count=1 -test.timeout=10m -test.v \
  -test.run '^TestLivePostgresV10ThousandRepoScale$' \
  -test.bench '^BenchmarkV10(ConcurrentProtocolThroughput|ScopedRBACAuthorize)$' \
  -test.benchtime "$bench_time" > "$scratch/go.log" || status=$?
cd "$repo_root"
if [[ "$mode" == json ]]; then
  cat "$scratch/go.log" >&2
else
  cat "$scratch/go.log"
fi
if (( status != 0 )); then
  exit "$status"
fi
python3 -B scripts/perf/scale_report.py "$mode" "$scratch/metadata.json" "$scratch/go.log"
