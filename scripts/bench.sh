#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

export ARKA_E2E_DATABASE_URL="${ARKA_E2E_DATABASE_URL:-postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable}"
export ARKA_TEST_S3_ENDPOINT="${ARKA_TEST_S3_ENDPOINT:-http://127.0.0.1:9000}"

results="$(mktemp)"
trap 'rm -f "$results"' EXIT
go test -count=1 -v ./internal/e2e -run '^TestLivePostgresV10ThousandRepoScale$' \
  -bench '^BenchmarkV10(ConcurrentProtocolThroughput|ScopedRBACAuthorize)$' \
  -benchtime "${ARKA_BENCH_TIME:-2s}" | tee "$results"

awk '
  /V10_SCALE / {
    scale[++n] = sprintf("| %s | %s | %s |", $(NF-2), $(NF-1), $NF)
  }
  /V10_PROTOCOL / {
    load = sprintf("| 128-repo scale load (PUT + GET) | %s | %s | %s | %s | %s |", $(NF-6), $(NF-3), $(NF-2), $(NF-1), $NF)
  }
  /^BenchmarkV10(ConcurrentProtocolThroughput|ScopedRBACAuthorize)(-[0-9]+)?[[:space:]]/ && /ops\/s/ {
    for (i = 3; i < NF; i += 2) values[$(i+1)] = $i
    bench[++m] = sprintf("| %s | %s | %s | %s | %s | %s |", $1, $2, values["ops/s"], values["p50-ms"], values["p95-ms"], values["p99-ms"])
  }
  END {
    if (n != 4 || load == "" || m != 2) {
      print "Expected live scale and benchmark results were not collected." > "/dev/stderr"
      exit 1
    }
    print "\n| 1,000-repo operation | Calls | Elapsed (ms) |"
    print "|---|---:|---:|"
    for (i = 1; i <= n; i++) print scale[i]
    print "\n| Workload (16 workers) | Operations | Ops/s | p50 (ms) | p95 (ms) | p99 (ms) |"
    print "|---|---:|---:|---:|---:|---:|"
    print load
    for (i = 1; i <= m; i++) print bench[i]
  }
' "$results"
