#!/usr/bin/env bash
# ci-aggregate.sh decides the result of the CI job, the one check the ruleset requires, from the
# results of the jobs it needs. Every job must succeed, except that dependency-review, which runs on
# pull requests only, may be skipped in a run of main, and of a v2 tag on a commit of main, as pull
# requests reviewed those. A manual run of another branch fails, as its result would count for the
# pull request of that branch without the review. It reads:
#   NEEDS          toJSON(needs)
#   EXPECTED_JOBS  the number of jobs CI needs
#   REF            github.ref
# and, for a tag, origin/main in the checkout.
#
# Exit codes: 0 when every job succeeded; 1 when a job failed, was cancelled or was skipped; 2 when
# the results cannot be read or are not those of EXPECTED_JOBS jobs.
set -euo pipefail

: "${NEEDS:?}" "${EXPECTED_JOBS:?}" "${REF:?}"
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
# reviewed: whether pull requests reviewed the commits of this run.
reviewed() {
  [[ $REF != refs/heads/main ]] || return 0
  [[ $REF == refs/tags/v2.* ]] && git merge-base --is-ancestor HEAD refs/remotes/origin/main
}

failed=''
while read -r job result; do
  [[ $result != success ]] || continue
  if [[ "$job $result" == 'dependency-review skipped' ]]; then
    ! reviewed || continue
    result+=' (only main and v2 tags on commits of main can do without it)'
  fi
  failed+=", $job $result"
done <<<"$results"
if [[ -n $failed ]]; then
  echo "::error title=CI::Jobs that did not succeed: ${failed#, }"
  exit 1
fi
