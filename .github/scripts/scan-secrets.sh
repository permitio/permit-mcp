#!/usr/bin/env bash
# scan-secrets.sh <revisions> scans commits for secrets with the gitleaks that tools/binaries.lock
# pins (.github/scripts/fetch-tool.sh gitleaks). <revisions> is one of:
#   <base>..<head>  the commits of a pull request
#   HEAD            the history of the checked-out commit
#   --all           the history of every branch and tag in the clone
#
# The rules come from .gitleaks.toml and the reviewed false positives from
# .github/gitleaks-accept.txt, both read from <base>, or from HEAD in the other two forms, so a pull
# request cannot loosen its own scan. gitleaks runs on a bare clone, where it finds no other
# configuration, and does not honor gitleaks:allow comments. Findings are printed without the
# secret. With SARIF_FILE set, the redacted report is written there. The step output `leaks` is the
# number of findings.
#
# Exit codes: 0 when nothing is found; 1 on a finding; 2 when the scan did not complete, which
# includes a shallow clone and a range without commits.
set -euo pipefail

fail() {
  echo "::error title=Secret scan::The scan did not complete: $*"
  exit 2
}

[[ $# -eq 1 && -n $1 ]] || fail "usage: scan-secrets.sh <base>..<head> | HEAD | --all"
revisions=$1
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
gitleaks=$root/bin/gitleaks
[[ -x $gitleaks ]] || fail "run .github/scripts/fetch-tool.sh gitleaks first"
[[ $(git rev-parse --is-shallow-repository) == false ]] || fail "the clone is shallow"

rules_from=HEAD
log_opts=$revisions
case $revisions in
--all | HEAD) ;;
*..*)
  base=$(git rev-parse --verify --quiet "${revisions%%..*}^{commit}") || fail "no base commit"
  head=$(git rev-parse --verify --quiet "${revisions##*..}^{commit}") || fail "no head commit"
  rules_from=$base
  log_opts=$base..$head
  ;;
*) fail "unknown revisions" ;;
esac
[[ $revisions != HEAD ]] || log_opts=$(git rev-parse HEAD)

work=$(mktemp -d "${TMPDIR:-/tmp}/scan-secrets.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
git show "$rules_from:.gitleaks.toml" >"$work/config.toml" || fail "no .gitleaks.toml"
git show "$rules_from:.github/gitleaks-accept.txt" >"$work/reviewed" || fail "no accept list"
fingerprint='^([0-9a-f]{40}:[^:[:space:]]+:[a-z0-9-]+:[0-9]+)[[:space:]]+#[[:space:]]*[^[:space:]]'
: >"$work/accepted"
while IFS= read -r line || [[ -n $line ]]; do
  [[ ! $line =~ ^[[:space:]]*(#|$) ]] || continue
  [[ $line =~ $fingerprint ]] || fail "gitleaks-accept.txt has a line that is not a fingerprint and" \
    "a reason"
  echo "${BASH_REMATCH[1]}" >>"$work/accepted"
done <"$work/reviewed"

git clone --quiet --mirror --no-local . "$work/history.git" || fail "cloning failed"
commits=$(git -C "$work/history.git" rev-list --count "$log_opts") || fail "no such commits"
[[ $commits -gt 0 ]] || fail "there is no commit to scan"
status=0
(
  cd "$work/history.git"
  GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 "$gitleaks" git --config "$work/config.toml" \
    --redact --no-banner --no-color --ignore-gitleaks-allow \
    --gitleaks-ignore-path "$work/accepted" \
    --log-opts="--text --diff-merges=first-parent $log_opts" \
    --report-format sarif --report-path "$work/report.sarif" --exit-code 10 .
) >"$work/log" 2>&1 || status=$?
# gitleaks logs a git error and still exits 0, with the commits that it read.
if [[ $status -ne 0 && $status -ne 10 ]] || grep -Eq ' (ERR|FTL) ' "$work/log"; then
  "$root/.github/scripts/guard.sh" cat "$work/log"
  fail "gitleaks failed"
fi
leaks=$(jq -er '[.runs[].results[]] | length' "$work/report.sarif") || fail "no gitleaks report"
[[ $((status == 10)) -eq $((leaks > 0)) ]] || fail "the report disagrees with the exit code"
if [[ -n ${SARIF_FILE:-} ]]; then
  jq -e 'all(.runs[].results[].locations[].physicalLocation.region.snippet.text; . == "REDACTED")' \
    "$work/report.sarif" >/dev/null || fail "the report is not redacted"
  cp "$work/report.sarif" "$SARIF_FILE"
fi
echo "leaks=$leaks" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "gitleaks scanned $commits commits and found $leaks secrets"
if [[ $leaks -gt 0 ]]; then
  # shellcheck disable=SC2016 # $at is a variable of jq, not of the shell
  "$root/.github/scripts/guard.sh" jq -r '.runs[].results[]
    | .locations[0].physicalLocation as $at
    | "\(.partialFingerprints.commitSha[:12]) \($at.artifactLocation.uri):"
      + "\($at.region.startLine) \(.ruleId)"' "$work/report.sarif"
  echo "::error title=Secret scan::gitleaks found secrets. Revoke each one first: removing it from" \
    "the files leaves it in the history."
  exit 1
fi
