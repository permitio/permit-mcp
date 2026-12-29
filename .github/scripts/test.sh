#!/usr/bin/env bash
# test.sh runs the tests of both Go modules with the race detector and checks that they did their
# work: tools/cmd/checkgotest fails when a test failed or skipped, or when none ran, and the tests
# of the root module must cover at least MIN_COVERAGE percent of its statements (90 by default).
#
# Exit codes: 0 when all of that holds; 1 when a test failed or skipped or the coverage is too low;
# 2 when no test ran or the coverage cannot be read.
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
min=${MIN_COVERAGE:-90}
work=$(mktemp -d "${TMPDIR:-/tmp}/test.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
go -C "$root/tools" build -o "$work/checkgotest" ./cmd/checkgotest

# check_module <directory> [go test flags...]
check_module() {
  local module=$1 tested=0 checked=0
  shift
  echo "Tests of module $module"
  go -C "$root/$module" test -race -count=1 -shuffle=on -timeout 5m -json "$@" ./... \
    >"$work/events.json" || tested=$?
  "$root/.github/scripts/guard.sh" "$work/checkgotest" <"$work/events.json" || checked=$?
  if [[ $checked -ne 0 ]]; then
    echo "::error title=Tests::The tests of module $module did not all run and pass."
    exit "$checked"
  fi
  if [[ $tested -ne 0 ]]; then
    echo "::error title=Tests::go test exited $tested for module $module."
    exit 1
  fi
}

check_module . -covermode=atomic -coverpkg=./... "-coverprofile=$work/coverage.out"
total=$(go -C "$root" tool cover "-func=$work/coverage.out" |
  awk '$1 == "total:" { sub(/%/, "", $3); print $3 }')
if [[ ! $total =~ ^[0-9]+(\.[0-9]+)?$ ]]; then
  echo "::error title=Coverage::The coverage could not be read."
  exit 2
fi
echo "Coverage: $total% of statements; the minimum is $min%"
if ! awk -v total="$total" -v min="$min" 'BEGIN { exit !(total >= min) }'; then
  echo "::error title=Coverage::The tests cover $total% of statements, less than $min%."
  exit 1
fi
# These tests start many small programs, and macOS checks each new one: that takes a Mac minutes.
check_module tools -timeout 10m
