#!/usr/bin/env bash
# ci-aggregate.sh decides the result of the CI job, the one check the ruleset requires, from the
# results of the jobs it needs. Every job must succeed, except that dependency-review, which runs on
# pull requests only, may be skipped in any other run. It reads:
#   NEEDS          toJSON(needs)
#   EXPECTED_JOBS  the number of jobs CI needs
#   EVENT          github.event_name
#
# Exit codes: 0 when every job succeeded; 1 when a job failed, was cancelled or was skipped; 2 when
# the results cannot be read or are not those of EXPECTED_JOBS jobs.
set -euo pipefail

: "${NEEDS:?}" "${EXPECTED_JOBS:?}" "${EVENT:?}"
if ! results=$(jq -er 'to_entries[] | "\(.key) \(.value.result)"' <<<"$NEEDS" 2>/dev/null); then
  echo "::error title=CI::Could not read the job results."
  exit 2
fi
printf '%s\n' "$results"
count=$(wc -l <<<"$results" | tr -d ' ')
if [[ $count != "$EXPECTED_JOBS" ]]; then
  echo "::error title=CI::$count job results, expected $EXPECTED_JOBS."
  exit 2
fi
failed=''
while read -r job result; do
  [[ $result != success ]] || continue
  [[ $EVENT == pull_request || "$job $result" != 'dependency-review skipped' ]] || continue
  failed+=", $job $result"
done <<<"$results"
if [[ -n $failed ]]; then
  echo "::error title=CI::Jobs that did not succeed: ${failed#, }"
  exit 1
fi
