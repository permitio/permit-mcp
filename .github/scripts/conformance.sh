#!/usr/bin/env bash
# conformance.sh runs the MCP conformance suite against the built permit-mcp http, once for each
# version of the protocol that it serves. Only what the suite scores for a version can fail such a
# run, so the script also runs http-header-validation on its own: the suite does not score it, and
# the server passes it. The suite is installed from tools/conformance, with its
# lockfile, by the pnpm that tools/binaries.lock pins (.github/scripts/fetch-tool.sh pnpm); it needs
# node. tools/cmd/conformancepeers stands in for the identity provider and the Permit API, all on
# loopback. tools/conformance/expected-failures.yml lists what may fail, and why.
#
# Exit codes: 0 when only listed checks failed; 1 when another check failed, or a listed one passed;
# 2 when a run did not complete.
set -euo pipefail

fail() {
  echo "::error title=MCP conformance::The suite did not complete: $*"
  exit 2
}

root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
project=$root/tools/conformance
pnpm=$root/bin/pnpm
suite=$project/node_modules/@modelcontextprotocol/conformance/dist/index.js
guard=$root/.github/scripts/guard.sh
[[ -x $pnpm ]] || fail "run .github/scripts/fetch-tool.sh pnpm first"
command -v node >/dev/null || fail "node is not installed; tools/conformance/.nvmrc names the version"
work=$(mktemp -d "${TMPDIR:-/tmp}/conformance.XXXXXX")
trap 'rm -rf -- "$work"' EXIT

"$guard" "$pnpm" --dir "$project" install --frozen-lockfile ||
  fail "the packages were not installed"
[[ -f $suite ]] || fail "there is no suite at $suite"
(cd "$root" && go build -o "$work/permit-mcp" ./cmd/permit-mcp) || fail "the server did not build"
(cd "$root/tools" && go build -o "$work/conformancepeers" ./cmd/conformancepeers) ||
  fail "conformancepeers did not build"

status=0
# run_suite <name> <pattern of a line that says that checks ran> <flags of the suite>...
run_suite() {
  local name=$1 ran=$2 code=0
  shift 2
  echo "== $name"
  # The suite writes its results where it runs, and it gets nothing of the caller's environment.
  (cd "$work" && "$guard" "$work/conformancepeers" -server "$work/permit-mcp" -- \
    env -i "PATH=$PATH" "HOME=$work" node "$suite" server --url '{url}' "$@" \
    --expected-failures "$project/expected-failures.yml") | tee "$work/$name" || code=$?
  # The exit code of the suite alone does not tell a failed check from a suite that broke.
  if ((code == 0)) && grep -q 'Baseline check passed' "$work/$name" &&
    grep -q "$ran" "$work/$name"; then
    return
  elif ((code == 1)) &&
    grep -Eq 'Unexpected failures \(not in baseline\)|Stale baseline entries' "$work/$name"; then
    echo "::error title=MCP conformance::$name: a check failed that" \
      "tools/conformance/expected-failures.yml does not list, or a listed one passed."
    ((status == 2)) || status=1
  else
    echo "::error title=MCP conformance::The run of $name did not complete (exit $code)."
    status=2
  fi
}

for version in 2025-11-25 2026-07-28; do
  run_suite "$version" '^Total: [1-9]' --requirements "$version"
done
run_suite http-header-validation '^Passed: [1-9]' \
  --scenario http-header-validation --spec-version 2026-07-28
exit "$status"
