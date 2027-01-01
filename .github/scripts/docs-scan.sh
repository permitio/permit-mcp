#!/usr/bin/env bash
# docs-scan.sh [BASE] looks for secrets in a new copy of the docs that is committed, before it is
# pushed: in the commits since BASE, which is origin/main by default, and in all files of
# internal/docs/content/. Run it before each push of that folder, as this repository is public. CI
# scans the commits alone. That scan reads each changed block for itself, so it misses a key that
# has a line between its first and its last one that did not change.
#
# It needs the gitleaks that .github/scripts/fetch-tool.sh gitleaks installs. Findings are printed
# without the secret. A gitleaks:allow comment in the text does not count.
#
# Exit codes: 0 when nothing is found; 1 on a finding; 2 when a scan did not complete.
set -Eeuo pipefail

fail() {
  echo "::error title=Docs scan::The scan did not complete: $*"
  exit 2
}
trap 'fail "line $LINENO failed"' ERR

[[ $# -eq 0 || $# -eq 1 && -n $1 ]] || fail "usage: docs-scan.sh [BASE]"
base=${1:-origin/main}
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd -- "$root"
guard=.github/scripts/guard.sh
content=internal/docs/content
[[ -d $content ]] || fail "there is no folder $content"
changes=$(git status --porcelain -- "$content")
[[ -z $changes ]] || fail "$content has changes that are not committed"

# Both scans run, so that one run shows every finding.
scanned=0
.github/scripts/scan-secrets.sh "$base..HEAD" || scanned=$?
[[ $scanned -le 1 ]] || fail "the commits were not scanned"

work=$(mktemp -d "${TMPDIR:-/tmp}/docs-scan.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
: >"$work/accepted"
status=0
# Only at this level gitleaks says which folders its default rules leave out, such as node_modules.
bin/gitleaks dir "$content" --config .gitleaks.toml --redact --no-banner --no-color \
  --log-level debug --ignore-gitleaks-allow --gitleaks-ignore-path "$work/accepted" \
  --report-format sarif --report-path "$work/report.sarif" --exit-code 10 \
  >"$work/log" 2>&1 || status=$?
# gitleaks goes on after an error and after a file or folder that it skips, and still exits 0. The
# second field of a line is its level.
awk '$2 ~ /^(ERR|FTL)$/ || $3 == "skipping" && $4 != "empty"' "$work/log" >"$work/skipped"
if [[ $status -ne 0 && $status -ne 10 || -s $work/skipped ]]; then
  # At this level it also logs what it decodes, in full, and that can be a secret.
  awk '$2 != "DBG" || $3 == "skipping"' "$work/log" >"$work/shown"
  "$guard" cat "$work/shown"
  fail "the files were not scanned, or not all of them. The log above says why"
fi
# gitleaks does not say that it leaves out an archive, or a page named like one, as v1.brief.md is.
size=$(($(find "$content" -type f -exec cat {} + | wc -c)))
grep -q " scanned ~$size bytes " "$work/log" ||
  fail "not all of the files were scanned. They have $size bytes, and gitleaks read less"
leaks=$(jq -er '[.runs[].results[]] | length' "$work/report.sarif") ||
  fail "the files were not scanned"
[[ $((status == 10)) -eq $((leaks > 0)) ]] || fail "the report disagrees with the exit code"
if [[ $leaks -gt 0 ]]; then
  echo "gitleaks found $leaks secrets in the text of the docs:"
  # shellcheck disable=SC2016 # $at is a variable of jq, not of the shell
  "$guard" jq -r '.runs[].results[] | .locations[0].physicalLocation as $at
    | "\($at.artifactLocation.uri):\($at.region.startLine) \(.ruleId)"' "$work/report.sarif"
else
  echo "gitleaks found no secret in the text of the docs"
fi
[[ $scanned -eq 0 && $leaks -eq 0 ]] || {
  echo "::error title=Docs scan::Do not push this copy. Remove a real secret from the docs and" \
    "revoke it. A sample goes into tools/cmd/docstext/samples.go. Convert the docs again, and" \
    "replace the commit: when another one follows, the scan still reads this one."
  exit 1
}
