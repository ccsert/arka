#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GITHUB_STEP_SUMMARY="$work/step-summary.md"

# A transient plugin download is safe to retry. Publishing and Arka reads
# must never enter this loop, even if the server returns a similar error.
(
  # shellcheck source=scripts/cli-matrix-maven.sh
  source "$root/scripts/cli-matrix-maven.sh"
  cd "$work"
  export ARKA_MATRIX_PASSWORD=test-only MATRIX_MVN_TOKEN=test-only
  sleep() { :; }
  mvn() {
    printf '%s\n' "$*" >> attempts
    [[ -z ${ARKA_MATRIX_PASSWORD:-} && -z ${MATRIX_MVN_TOKEN:-} ]] || return 91
    case "$*" in *' deploy '*|*altDeploymentRepository*|*remoteRepositories*) return 92 ;; esac
    if [[ $case_name == recovered && $(wc -l < attempts) -ge 2 ]]; then return 0; fi
    echo "$message"
    return 17
  }
  for case_name in recovered unavailable denied different; do
    case $case_name in
      recovered) message='from/to matrix-central (https://example.test): Remote host terminated the handshake'; count=2; want=0 ;;
      unavailable) message='from/to matrix-central (https://example.test): status code: 503'; count=3; want=17 ;;
      denied) message='from/to matrix-central (https://example.test): status code: 403'; count=1; want=17 ;;
      different) message='from/to matrix (http://localhost): connection reset'; count=1; want=17 ;;
    esac
    : > attempts
    rc=0
    prepare_maven_plugins >warmup.log 2>&1 || rc=$?
    [[ $rc == "$want" && $(wc -l < attempts) -eq $count ]]
  done
)

# Probe only a local image, without mounting the fixture or passing credentials.
(
  # shellcheck source=scripts/cli-matrix-formats.sh
  source "$root/scripts/cli-matrix-formats.sh"
  ARKA_MATRIX_CLIENT_IMAGE=fixture:local
  docker() {
    case "$*" in
      'image inspect -f {{.Id}} fixture:local') echo sha256:fixture ;;
      'run --rm --pull never --network none --entrypoint helm sha256:fixture version --template {{.Version}}') echo "$helm_version" ;;
      'run --rm --pull never --network none --entrypoint conan sha256:fixture --version') echo 'Conan version 2.22.2' ;;
      *) return 1 ;;
    esac
  }
  helm_version=v3.19.0
  [[ $(matrix_cached_tool_image helm) == sha256:fixture ]]
  [[ $(matrix_cached_tool_image conan) == sha256:fixture ]]
  helm_version=v3.18.0
  if matrix_cached_tool_image helm || matrix_cached_tool_image cargo; then exit 1; fi
)

# A mock Docker child writes the same result file as the real fast client container.
mkdir "$work/bin"
cat >"$work/bin/docker" <<'MOCK'
#!/usr/bin/env bash
set -eu
case $1 in
  build) exit 0 ;;
  run)
    while [[ $# -gt 0 ]]; do
      case $1 in
        *:/matrix-results) rows="${1%:/matrix-results}/fast.tsv" ;;
      esac
      shift
    done
    if [[ ${MOCK_SIGNAL_DIR:-} ]]; then
      write_final_row() {
        trap '' INT TERM
        printf '%s\n' "$1" >"$MOCK_SIGNAL_DIR/received"
        sleep 0.15
        printf 'raw\tPASS\tDocker completed cleanup\n' >"$rows"
        exit 0
      }
      trap 'write_final_row SIGINT' INT
      trap 'write_final_row SIGTERM' TERM
      printf '%s\n' "$$" >"$MOCK_SIGNAL_DIR/ready"
      for ((i=0; i<100; i++)); do sleep 0.1; done
      exit 99
    fi
    printf '%s' "${MOCK_DOCKER_ROWS:-}" >"$rows"
    exit "${MOCK_DOCKER_RC:-0}" ;;
  compose) exit 1 ;;
esac
MOCK
chmod +x "$work/bin/docker"
rc=0
rows=$'raw\tPASS\tfixture passed\nmaven\tFAIL\tassertion failed\nnpm\tSKIPPED\tupstream unavailable\nconan\tMISSING_TOOL\tconan missing | no fallback\n'
MOCK_DOCKER_ROWS="$rows" PATH="$work/bin:$PATH" "$root/scripts/cli-matrix.sh" --mode=docker --clients=curl,mvn,npm,conan \
  --fail-on-missing-tool --report-json "$work/fast.json" --report-md "$work/fast.md" >"$work/stdout" || rc=$?
[[ $rc == 1 ]]
jq -e '.counts == {passed:1, failed:1, skipped:1, missing_tool:1}
  and [.results[].format] == ["raw", "maven", "npm", "conan"]
  and [.results[].status] == ["passed", "failed", "skipped", "missing_tool"]' "$work/fast.json" >/dev/null
grep -Fq 'conan missing &#124; no fallback' "$work/fast.md"
cmp "$work/fast.md" "$work/stdout"
grep -Fq 'Fast 9 Real Clients' "$GITHUB_STEP_SUMMARY"

check_fast_exit() {
  local expected=$1 docker_rc=$2 row=$3 actual=0
  shift 3
  MOCK_DOCKER_ROWS="$row" MOCK_DOCKER_RC="$docker_rc" PATH="$work/bin:$PATH" \
    "$root/scripts/cli-matrix.sh" --mode=docker --clients=raw "$@" >"$work/status.log" || actual=$?
  if [[ $actual != "$expected" ]]; then
    cat "$work/status.log" >&2
    printf 'Expected fast exit %s, got %s\n' "$expected" "$actual" >&2
    return 1
  fi
}
check_fast_exit 0 0 $'raw\tPASS\tpassed\n' --fail-on-missing-tool
check_fast_exit 1 0 ''
check_fast_exit 1 0 $'raw\tFAIL\tassertion failed\n'
check_fast_exit 0 0 $'raw\tSKIPPED\tfixture unavailable\n'
check_fast_exit 1 0 $'raw\tSKIPPED\tfixture unavailable\n' --fail-on-missing-tool
check_fast_exit 1 0 $'raw\tMISSING_TOOL\ttool unavailable\n' --fail-on-missing-tool
check_fast_exit 42 42 '' --fail-on-missing-tool

PATH="$work/bin:$PATH" python3 - "$root" "$work" <<'PY'
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time

root, work = map(Path, sys.argv[1:])
for sig in (signal.SIGTERM, signal.SIGINT):
    directory = work / sig.name
    directory.mkdir()
    with subprocess.Popen(
        [root / "scripts/cli-matrix.sh", "--mode=docker", "--clients=raw",
         "--report-json", directory / "results.json"],
        stdout=subprocess.DEVNULL, env=dict(os.environ, MOCK_SIGNAL_DIR=str(directory)),
    ) as process:
        ready = directory / "ready"
        try:
            deadline = time.monotonic() + 5
            while not (ready.exists() and ready.stat().st_size):
                if time.monotonic() >= deadline or process.poll() is not None:
                    raise AssertionError("mock Docker child did not become ready")
                time.sleep(0.02)
            process.send_signal(sig)
            assert process.wait(timeout=5) == 128 + sig, sig.name
            assert (directory / "received").read_text().strip() == sig.name
            row, = json.loads((directory / "results.json").read_text())["results"]
            assert row["status"] == "passed" and row["reason"] == "Docker completed cleanup", row
        except BaseException:
            if process.poll() is None:
                process.kill()
            if ready.exists() and ready.stat().st_size:
                try:
                    os.kill(int(ready.read_text()), signal.SIGTERM)
                except ProcessLookupError:
                    pass
            raise
PY

# Exercise the real local preflight with no crane on PATH, even on hosts that have it installed.
mkdir "$work/restricted" "$work/mounted-scripts"
cp "$root/scripts/cli-matrix.sh" "$root/scripts/cli-matrix-report.py" "$work/mounted-scripts/"
for tool in bash dirname mktemp python3 jq curl rm; do
  ln -s "$(command -v "$tool")" "$work/restricted/$tool"
done
rc=0
PATH="$work/restricted" "$work/mounted-scripts/cli-matrix.sh" --clients=crane --fail-on-missing-tool \
  --report-json "$work/missing.json" >/dev/null || rc=$?
[[ $rc == 2 ]]
jq -e '.counts.missing_tool == 1 and .results[0].format == "oci"' "$work/missing.json" >/dev/null

# The full entry point must count every expected format and fail on missing Docker Compose.
rc=0
PATH="$work/bin:$PATH" "$root/scripts/cli-matrix-all.sh" --report-dir "$work/full" >"$work/full.log" 2>&1 || rc=$?
[[ $rc == 1 ]]
jq -e '.counts == {passed:0, failed:0, skipped:0, missing_tool:26}
  and .failedWaves == ["core","wave2","wave3"]
  and ([.results[].format]|unique|length) == 26' "$work/full/summary.json" >/dev/null

rc=0
PATH="$work/bin:$PATH" "$root/scripts/cli-matrix-all.sh" --wave core --formats npm \
  --report-dir "$work/core" >/dev/null 2>&1 || rc=$?
[[ $rc == 1 ]]
jq -e '.counts.missing_tool == 1 and [.results[].format] == ["npm"]' "$work/core/summary.json" >/dev/null

# A missing row caused by interrupted setup is a failure, not a skip or a success.
rc=0
python3 "$root/scripts/cli-matrix-report.py" --name incomplete --rows-dir "$work" \
  --wave core=maven --report-json "$work/incomplete.json" >/dev/null || rc=$?
[[ $rc == 1 ]]
jq -e '.counts.failed == 1 and .results[0].status == "failed"' "$work/incomplete.json" >/dev/null

# The subprocess can fail after every client assertion, e.g. in teardown.
printf 'helm\tPASS\tclient completed\n' > "$work/wave2.tsv"
rc=0
python3 "$root/scripts/cli-matrix-report.py" --name teardown --rows-dir "$work" \
  --wave wave2=helm --failed-wave wave2 --require-complete \
  --report-json "$work/teardown.json" --report-md "$work/teardown.md" >/dev/null || rc=$?
[[ $rc == 1 ]]
jq -e '.counts.passed == 1 and .failedWaves == ["wave2"]' "$work/teardown.json" >/dev/null
grep -q 'Matrix failed.*wave2' "$work/teardown.md"

diagnostic=$'*stars* _under_ `code` [link](https://example.test) \\ | <b>bold</b> & &#42;'
printf 'npm\tPASS\t%s\n' "$diagnostic" >"$work/core.tsv"
python3 "$root/scripts/cli-matrix-report.py" --name escaped --rows-dir "$work" \
  --wave core=npm --report-json "$work/escaped.json" --report-md "$work/escaped.md" >/dev/null
jq -e --arg text "$diagnostic" '.results[0].reason == $text' "$work/escaped.json" >/dev/null
python3 - "$work/escaped.md" "$diagnostic" <<'PY'
import html
from pathlib import Path
from string import punctuation
import sys

row = Path(sys.argv[1]).read_text().splitlines()[-1]
detail = row.split("|")[4].strip()
assert not set(detail) & (set(punctuation) - set("&#;")), detail
assert detail.count("&") == detail.count("&#"), detail
assert html.unescape(detail) == sys.argv[2], detail
PY

printf '%s\0' internal/formats/golang/driver.go internal/formats/npm/driver.go \
  internal/formats/npm/other.go 'internal/formats/swift/with a space.go' docs/zh-CN/guides/ohpm.md |
  "$root/scripts/cli-matrix-shards.sh" |
  jq -e '.include == [{wave:"core",formats:"npm"}, {wave:"wave2",formats:"go,ohpm"},
    {wave:"wave3",formats:"swift"}]' >/dev/null
for path in internal/core/kernel.go internal/spi/format.go internal/protocol/router.go \
  internal/httpapi/server.go internal/auth/auth.go internal/storage/s3/store.go \
  internal/store/postgres/migrations/0001_init.sql internal/security/crypto/key.go \
  internal/config/config.go internal/domain/models.go internal/observability/tracing.go \
  pkg/api/types.go cmd/arka/main.go \
  scripts/cli-matrix.sh scripts/cli-matrix-report.py; do
  printf '%s\0' "$path" | "$root/scripts/cli-matrix-shards.sh" |
    jq -e '([.include[].wave] == ["core", "wave2", "wave3"]) and
      ([.include[].formats|split(",")[]]|unique|length == 26)' >/dev/null
done
printf '%s\0' docs/README.md | "$root/scripts/cli-matrix-shards.sh" | jq -e '.include == []' >/dev/null

(
  mkdir "$work/repo"
  cd "$work/repo"
  git init -q
  git -c user.name=Matrix -c user.email=matrix@example.test -c commit.gpgSign=false \
    -c core.hooksPath=/dev/null commit --allow-empty -qm base
  base=$(git rev-parse HEAD)
  mkdir -p internal/formats/npm
  touch internal/formats/npm/driver.go
  git add internal/formats/npm/driver.go
  git -c user.name=Matrix -c user.email=matrix@example.test -c commit.gpgSign=false \
    -c core.hooksPath=/dev/null commit -qm change
  head=$(git rev-parse HEAD)
  "$root/scripts/cli-matrix-shards.sh" "$base" "$head" |
    jq -e '.include == [{wave:"core",formats:"npm"}]' >/dev/null
  if "$root/scripts/cli-matrix-shards.sh" "$base" 0000000000000000000000000000000000000000 \
      >"$work/bad-diff.out" 2>"$work/bad-diff.err"; then
    printf 'Expected an unresolved SHA to fail\n' >&2
    exit 1
  fi
  [[ ! -s $work/bad-diff.out && -s $work/bad-diff.err ]]
  if "$root/scripts/cli-matrix-shards.sh" '' "$head" >"$work/empty-diff.out" 2>"$work/empty-diff.err"; then
    printf 'Expected an empty SHA to fail\n' >&2
    exit 1
  fi
  [[ ! -s $work/empty-diff.out && -s $work/empty-diff.err ]]
)
printf 'CLI matrix reporting and shard selection passed\n'
