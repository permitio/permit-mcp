#!/usr/bin/env bash
# spec-drift.sh compares the published specifications of the Permit API and the PDP with the pinned
# ones in internal/catalog/spec/, and lists the operations that were added, removed or changed in a
# GitHub issue: the open one of an earlier run, or else a new one. A comment on the open one says
# when its list has changed. It never changes the pin.
#
# The PDP publishes a specification for each version, and the highest version counts. The command in
# internal/catalog/gen compares. It leaves out what no catalog has, such as examples.
#
# Needs go, curl, jq and gh, GH_TOKEN with issues: write, and GITHUB_REPOSITORY. PERMIT_API_URL and
# PDP_API_URL replace the places that the specifications are published at.
#
# Exit codes: 0 when nothing differs; 1 when operations differ and the issue lists them; 2 when it
# did not complete, which includes a specification that cannot be fetched or read.
set -euo pipefail

fail() {
  echo "::error title=Specification drift::The check did not complete: $*"
  exit 2
}

[[ $# -eq 0 ]] || fail "usage: spec-drift.sh"
[[ -n ${GH_TOKEN:-} ]] || fail "GH_TOKEN is not set"
repo=${GITHUB_REPOSITORY:-}
[[ -n $repo ]] || fail "GITHUB_REPOSITORY is not set"
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd) ||
  fail "the repository was not found"
guard=$root/.github/scripts/guard.sh
work=$(mktemp -d "${TMPDIR:-/tmp}/spec-drift.XXXXXX") || fail "creating a directory failed"
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/published" || fail "creating a directory failed"

# fetch <url> <name> saves a published specification under the name of the pinned one.
fetch() {
  echo "Fetching $1"
  "$guard" curl --disable --fail --silent --show-error --location --proto '=https,http' \
    --proto-redir '=https' --retry 2 --connect-timeout 20 --max-time 60 --max-filesize 20000000 \
    --output "$work/published/$2" "$1" || fail "$1 could not be fetched"
}

# A release is above its candidates. A version of another form fails the check, as its place in the
# order is not known. \A and \z are the ends of the text, where ^ and $ are those of a line.
gh api 'repos/permitio/PDP/contents/api?ref=gh-pages' >"$work/versions.json" ||
  fail "the versions of the PDP could not be listed"
version=$(jq -er '
  def order: capture("\\Av(?<a>[0-9]+)\\.(?<b>[0-9]+)\\.(?<c>[0-9]+)(-rc(?<rc>[0-9]+))?\\z")
    // error | [(.a, .b, .c | tonumber), (.rc // infinite | tonumber)];
  [.[] | select(.type == "dir") | .name | select(test("\\Av[0-9]"))]
  | max_by(order) // empty' "$work/versions.json" 2>/dev/null) ||
  fail "the PDP lists no version, or one that is not like v1.2.3 or v1.2.3-rc4"

api_url=${PERMIT_API_URL:-https://api.permit.io}/v2/openapi.json
pdp_url=${PDP_API_URL:-https://permitio.github.io/PDP/api}/$version/openapi.json
fetch "$api_url" permit-api.json
fetch "$pdp_url" pdp.json

# go run would hide the exit code.
go -C "$root" build -o "$work/gen" ./internal/catalog/gen || fail "building the command failed"
compared=0
"$work/gen" drift "$root/internal/catalog/spec" "$work/published" \
  >"$work/report.md" 2>"$work/errors" || compared=$?
case $compared in
0)
  echo "The published specifications have the operations of the pinned ones."
  exit 0
  ;;
1) "$guard" cat "$work/report.md" || fail "the report could not be shown" ;;
*)
  "$guard" cat "$work/errors" || true
  fail "the specifications could not be compared; the log above says why"
  ;;
esac

{
  echo "The published API specifications differ from the pinned ones in \`internal/catalog/spec/\`."
  echo "An operation is also listed as changed when a schema that it uses changed."
  echo "CONTRIBUTING.md says how to update a pin."
  echo
  echo "- Permit API: $api_url"
  echo "- PDP: $pdp_url"
  cat "$work/report.md"
} >"$work/body.md" || fail "writing the text of the issue failed"

# The list has pull requests too. The search of GitHub is not used, as it lags behind.
title="The published API specifications differ from the pinned ones"
gh api "repos/$repo/issues?state=open&creator=github-actions%5Bbot%5D&per_page=100" --paginate \
  >"$work/issues.json" || fail "the open issues could not be listed"
number=$(jq -rs --arg title "$title" '
  [.[][] | select(.title == $title and (has("pull_request") | not)) | .number] | min // empty' \
  "$work/issues.json") || fail "the list of open issues could not be read"
if [[ -n $number ]]; then
  jq -r --argjson number "$number" '.[] | select(.number == $number) | .body // ""' \
    "$work/issues.json" >"$work/before.md" || fail "the text of issue $number could not be read"
  gh api --method PATCH "repos/$repo/issues/$number" -F "body=@$work/body.md" --silent ||
    fail "issue $number could not be updated"
  # GitHub tells nobody of an edited text. White space does not count: the website changes it.
  diff -wB "$work/before.md" "$work/body.md" >/dev/null ||
    gh api --method POST "repos/$repo/issues/$number/comments" \
      -f "body=The list has changed." --silent ||
    fail "issue $number was updated, but the comment that says so could not be written"
  outcome="updated issue $number"
else
  number=$(gh api --method POST "repos/$repo/issues" -f "title=$title" -F "body=@$work/body.md" \
    --jq .number) || fail "the issue could not be opened"
  outcome="opened issue $number"
fi
echo "::warning title=Specification drift::The published specifications differ; $outcome."
exit 1
