#!/usr/bin/env bash
# trufflehog-verified.sh scans the history of every branch in the clone with the TruffleHog that
# tools/binaries.lock pins (.github/scripts/fetch-tool.sh trufflehog) for secrets that still work.
# TruffleHog verifies a candidate by signing in with it at its provider, which may log the attempt.
#
# The log of a public repository is public, so it gets the number of verified secrets and their
# detectors, never a secret or where it is. A maintainer finds that by running TruffleHog on a
# clone. The step output `verified` is the number of verified secrets.
#
# Exit codes: 0 when no secret is verified; 1 when one is; 2 when the scan did not complete.
set -euo pipefail

fail() {
  echo "::error title=TruffleHog::The scan did not complete: $*"
  exit 2
}

root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
trufflehog=$root/bin/trufflehog
[[ -x $trufflehog ]] || fail "run .github/scripts/fetch-tool.sh trufflehog first"
[[ $(git rev-parse --is-shallow-repository) == false ]] || fail "the clone is shallow"
work=$(mktemp -d "${TMPDIR:-/tmp}/trufflehog.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
status=0
"$trufflehog" git "file://$PWD" --results=verified --json --no-update --fail \
  --fail-on-scan-errors >"$work/results" 2>"$work/log" || status=$?
verified=$(jq -s length "$work/results" 2>/dev/null) || fail "the results are not JSON"
if [[ $verified -gt 0 ]]; then
  echo "verified=$verified" >>"${GITHUB_OUTPUT:-/dev/null}"
  detectors=$(jq -rs '[.[].DetectorName | tostring | gsub("[^A-Za-z0-9 ._-]"; "?")] | unique
    | join(", ")' "$work/results")
  echo "::error title=TruffleHog::$verified secrets in the history still work ($detectors). Revoke" \
    "each one where it was issued."
  exit 1
fi
[[ $status -eq 0 ]] || fail "TruffleHog exited $status"
chunks=$(jq -rR 'fromjson? | select(.msg == "finished scanning") | .chunks' "$work/log")
[[ ${chunks:-0} -gt 0 ]] || fail "TruffleHog scanned nothing"
echo "verified=0" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "TruffleHog scanned $chunks chunks and verified no secret"
