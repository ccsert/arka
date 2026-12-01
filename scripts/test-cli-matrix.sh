#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GITHUB_STEP_SUMMARY="$work/step-summary.md"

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
        --fail-on-missing-tool) strict=true ;;
      esac
      shift
    done
    printf 'raw\tPASS\tfixture passed\nmaven\tFAIL\tassertion failed\nnpm\tSKIPPED\tupstream unavailable\nconan\tMISSING_TOOL\tconan missing | no fallback\n' >"$rows"
    [[ ${strict:-} == true ]] && exit 1
    exit 0 ;;
  compose) exit 1 ;;
esac
MOCK
chmod +x "$work/bin/docker"
rc=0
PATH="$work/bin:$PATH" "$root/scripts/cli-matrix.sh" --mode=docker --clients=curl,mvn,npm,conan \
  --fail-on-missing-tool --report-json "$work/fast.json" --report-md "$work/fast.md" >"$work/stdout" || rc=$?
[[ $rc == 1 ]]
jq -e '.counts == {passed:1, failed:1, skipped:1, missing_tool:1}
  and [.results[].format] == ["raw", "maven", "npm", "conan"]
  and [.results[].status] == ["passed", "failed", "skipped", "missing_tool"]' "$work/fast.json" >/dev/null
grep -Fq 'conan missing &#124; no fallback' "$work/fast.md"
cmp "$work/fast.md" "$work/stdout"
grep -Fq 'Fast 9 Real Clients' "$GITHUB_STEP_SUMMARY"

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
  and ([.results[].format]|unique|length) == 26' "$work/full/summary.json" >/dev/null

rc=0
PATH="$work/bin:$PATH" "$root/scripts/cli-matrix-all.sh" --wave core --formats npm \
  --report-dir "$work/core" >/dev/null 2>&1 || rc=$?
[[ $rc == 1 ]]
jq -e '.counts.missing_tool == 1 and [.results[].format] == ["npm"]' "$work/core/summary.json" >/dev/null

# A missing row caused by interrupted setup is a failure, not a skip or a success.
python3 "$root/scripts/cli-matrix-report.py" --name incomplete --rows-dir "$work" \
  --wave core=maven --report-json "$work/incomplete.json" >/dev/null
jq -e '.counts.failed == 1 and .results[0].status == "failed"' "$work/incomplete.json" >/dev/null

printf '%s\0' internal/formats/golang/driver.go internal/formats/npm/driver.go \
  internal/formats/npm/other.go 'internal/formats/swift/with a space.go' docs/zh-CN/guides/ohpm.md |
  "$root/scripts/cli-matrix-shards.sh" |
  jq -e '.include == [{wave:"core",formats:"npm"}, {wave:"wave2",formats:"go,ohpm"},
    {wave:"wave3",formats:"swift"}]' >/dev/null
printf '%s\0' scripts/cli-matrix.sh | "$root/scripts/cli-matrix-shards.sh" |
  jq -e '[.include[].formats|split(",")[]]|unique|length == 26' >/dev/null
printf '%s\0' README.md | "$root/scripts/cli-matrix-shards.sh" | jq -e '.include == []' >/dev/null
printf 'CLI matrix reporting and shard selection passed\n'
