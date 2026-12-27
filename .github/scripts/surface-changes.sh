#!/usr/bin/env bash
# surface-changes.sh BASE says what this checkout changes of what clients see of the MCP server,
# compared with the commit BASE: each change of internal/server/testdata/surface.json, BREAKING or
# non-breaking, in the log and, in CI, in the job summary. tools/cmd/surfacediff labels them. A label
# fails nothing; the tests of the server fail when the snapshot is out of date.
#
# Exit codes: 0 when they were compared, or BASE has no snapshot; 2 when they were not compared.
set -euo pipefail

fail() {
  echo "::error title=Surface changes::Not compared: $*"
  exit 2
}

[[ $# -eq 1 ]] || fail "usage: surface-changes.sh <base commit>"
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
snapshot=internal/server/testdata/surface.json
cd "$root"
git rev-parse --verify --quiet --end-of-options "$1^{commit}" >/dev/null ||
  fail "there is no commit $1; fetch it first"
if ! git cat-file -e "$1:$snapshot" 2>/dev/null; then
  echo "$1 has no $snapshot: there is nothing to compare."
  exit 0
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/surface-changes.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
git show "$1:$snapshot" >"$work/base.json" || fail "git could not read the snapshot of $1"
(cd tools && go build -o "$work/surfacediff" ./cmd/surfacediff) || fail "surfacediff did not build"
"$work/surfacediff" "$work/base.json" "$root/$snapshot" >"$work/changes" ||
  fail "surfacediff failed"
.github/scripts/guard.sh cat "$work/changes"
# A change is a line that starts with its label, so none can end the block.
if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
  {
    printf '### What clients see\n\n```text\n'
    cat "$work/changes"
    printf '```\n'
  } >>"$GITHUB_STEP_SUMMARY"
fi
