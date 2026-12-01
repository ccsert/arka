#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

case "${1:-}" in
  mixed-upload|hot-index)
    scenario="$1"
    shift
    exec go run ./scripts/perf/httpbench --scenario "$scenario" "$@"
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

run_bench() {
  go test -ldflags "$ldflags" -count=1 -v ./internal/e2e -run '^TestLivePostgresV10ThousandRepoScale$' \
    -bench '^BenchmarkV10(ConcurrentProtocolThroughput|ScopedRBACAuthorize)$' -benchtime "$bench_time"
}
if [[ "$mode" == json ]]; then
  run_bench | tee "$scratch/go.log" >&2
else
  run_bench | tee "$scratch/go.log"
fi
python3 -B scripts/perf/scale_report.py "$mode" "$scratch/metadata.json" "$scratch/go.log"
