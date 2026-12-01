#!/usr/bin/env bash
set -euo pipefail

log=$(mktemp)
trap 'rm -f "$log"' EXIT

# Refuse an aggregate Go success when the live Azure case was skipped or never reached.
status=not_run
rc=0
if curl --silent --show-error --output /dev/null --retry 20 --retry-all-errors \
    --retry-delay 1 --max-time 2 "$ARKA_TEST_AZURE_ENDPOINT?comp=list"; then
  make test-e2e 2>&1 | tee "$log" || rc=$?
  status=$(awk '/^--- (PASS|FAIL|SKIP): TestLiveAzureBlobPool \(/ { print tolower($2); exit }' "$log")
  status=${status%:}
  status=${status:-not_run}
fi

printf 'TestLiveAzureBlobPool: %s\n' "$status"
if [[ ${GITHUB_STEP_SUMMARY:-} ]]; then
  printf '## Azure Blob E2E (Azurite)\n\n| Test | Result |\n| --- | --- |\n| TestLiveAzureBlobPool | %s |\n' \
    "$status" >>"$GITHUB_STEP_SUMMARY"
fi
[[ $status == pass ]] || exit 1
exit "$rc"
