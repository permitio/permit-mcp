#!/usr/bin/env bash
set -euo pipefail

# A PR cannot opt out through its config, ignore file or inline allow comments.
trap 'echo "::error::Secret scan did not complete"; exit 2' ERR
work=$(mktemp -d)
test "$(git rev-parse --is-shallow-repository)" = false
git clone --quiet --mirror --no-local . "$work/history.git"
range=--all
touch "$work/accepted"
if [[ ${GITHUB_EVENT_NAME:-} == pull_request ]]; then
  git rev-parse --verify "${BASE_SHA:?}^{commit}" >/dev/null
  git rev-parse --verify "${HEAD_SHA:?}^{commit}" >/dev/null
  range="$BASE_SHA..$HEAD_SHA"
  if git cat-file -e "$BASE_SHA:.gitleaks.toml" 2>/dev/null; then
    git show "$BASE_SHA:.gitleaks.toml" >"$work/config.toml"
  else
    # Bootstrap the first PR before the base branch has the Permit rule.
    cat >"$work/config.toml" <<'TOML'
[extend]
useDefault = true
[[rules]]
id = "permit-api-key"
description = "Permit API key"
regex = 'permit_key_[A-Za-z0-9]{20,}'
TOML
  fi
else
  git show HEAD:.gitleaks.toml >"$work/config.toml"
  git show HEAD:.github/gitleaks-history.ignore >"$work/accepted"
  if grep -Evq '^(#.*|[0-9a-f]{40}:[^:]+:[a-z0-9-]+:[0-9]+)$' "$work/accepted"; then
    echo "::error::Expected a commit, path, rule and line number for each historical exception"
    exit 2
  fi
fi
cd "$work/history.git"
test "$(git rev-list --count "$range")" -gt 0
status=0
gitleaks git --config "$work/config.toml" --redact --no-banner --ignore-gitleaks-allow \
  --gitleaks-ignore-path="$work/accepted" --log-opts="--pretty=medium $range" \
  --report-format json --report-path "$work/report.json" \
  --exit-code 10 . >"$work/scan.log" 2>&1 || status=$?
if [[ $status != 0 && $status != 10 ]]; then
  echo "::error::Gitleaks did not complete"
  exit 2
fi
count=$(jq -er 'select(type == "array") | length' "$work/report.json")
echo "leaks=$count" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "Gitleaks reported $count matches"
if ((status == 10 || count > 0)); then
  exit 1
fi
