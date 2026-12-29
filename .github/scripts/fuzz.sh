#!/usr/bin/env bash
# fuzz.sh runs every fuzz target (func FuzzXxx) of the root Go module with go test -fuzz for
# FUZZ_TIME each: 10s by default, or a number above zero followed by ms, s, m, or x for a number of
# executions. go test -list finds the targets, so a new one runs without a change here. Targets run
# at once, at most one for each CPU, and -parallel splits the CPUs between them.
#
# tools/cmd/checkgotest judges each run, so a target that skips is a finding too. The output of the
# runs is printed when all have ended. A failed target is followed by how to run it again, and by
# the failing input that Go wrote under testdata/fuzz/ of its package, which stays there.
#
# Exit codes: 0 when every target passed; 1 when a target failed or skipped, even if another did not
# complete; 2 when it did not complete, which includes bad usage, tests that do not build and no
# target found.
set -euo pipefail

fail() {
  echo "::error title=Fuzzing::Fuzzing did not complete: $*"
  exit 2
}

[[ $# -eq 0 ]] || fail "usage: fuzz.sh"
# Go fuzzes without end when the time or the number is zero.
fuzz_time=${FUZZ_TIME:-10s}
[[ $fuzz_time =~ ^[1-9][0-9]*(ms|s|m|x)$ ]] ||
  fail "FUZZ_TIME is not a number above zero followed by ms, s, m or x, such as 10s"
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
guard=$root/.github/scripts/guard.sh
work=$(mktemp -d "${TMPDIR:-/tmp}/fuzz.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
go -C "$root/tools" build -o "$work/checkgotest" ./cmd/checkgotest ||
  fail "building checkgotest failed"
module=$(go -C "$root" list -m) || fail "go list failed"

# go test -list builds the tests of every package, and fails when one does not build.
listed=0
go -C "$root" test -json -list '^Fuzz' ./... >"$work/list.json" 2>"$work/list.errors" || listed=$?
if [[ $listed -ne 0 ]]; then
  jq -rj '.Output // empty' "$work/list.json" >>"$work/list.errors" || true
  "$guard" cat "$work/list.errors"
  fail "the fuzz targets could not be listed: go test exited $listed"
fi
jq -r 'select((.Output // "") | test("^Fuzz\\S*\n$")) | "\(.Package) \(.Output | rtrimstr("\n"))"' \
  "$work/list.json" | LC_ALL=C sort >"$work/targets" || fail "the list of targets could not be read"
packages=() targets=()
while read -r package target; do
  packages+=("$package") targets+=("$target")
done <"$work/targets"
count=${#targets[@]}
((count > 0)) || fail "no fuzz target was found"

cpus=$(getconf _NPROCESSORS_ONLN) || fail "the number of CPUs is unknown"
at_once=$((count < cpus ? count : cpus))
workers=$((cpus / at_once))

# run_target <number> runs one target, and keeps its events, errors and exit status in $work.
run_target() {
  local n=$1 status=0
  go -C "$root" test -json -run='^$' -fuzz="^${targets[n]}\$" -fuzztime="$fuzz_time" \
    -parallel="$workers" "${packages[n]}" >"$work/$n.json" 2>"$work/$n.errors" || status=$?
  echo "$status" >"$work/$n.status"
}

# report_failure <package> <target> <events> prints how to run the failed target again, and the
# input that Go wrote for it, if any.
report_failure() {
  local package=$1 target=$2 events=$3 directory input
  directory=.${package#"$module"}
  echo "::error title=Fuzzing::$target of $package failed; the log shows how to run it again."
  # Fuzzed text could forge this line: Go prints its own after the messages of the target, and only
  # a file at a path of the form that Go writes is read.
  input=$(jq -r '.Output // ""
    | capture("^ *Failing input written to (?<file>testdata/fuzz/\\w+/[0-9a-f]+)\n$").file' \
    "$events" | tail -n 1) || true
  if [[ ! -f $root/$directory/$input ]]; then
    echo "To run it again: go test -run='^$target\$' $directory"
    return
  fi
  echo "To run it again, save the input below as $directory/$input and run:" \
    "go test -run=$target/${input##*/} $directory"
  "$guard" cat "$root/$directory/$input"
}

echo "Fuzzing $count targets for $fuzz_time each, $at_once at a time with -parallel=$workers"
pids=()
for ((n = 0; n < count; n++)); do
  # bash 3.2 has no wait -n, so a further run waits for the oldest one.
  ((n < at_once)) || wait "${pids[n - at_once]}" || true
  run_target "$n" &
  pids+=("$!")
done
wait

passed=0 failed=0 incomplete=0
for ((n = 0; n < count; n++)); do
  package=${packages[n]} target=${targets[n]}
  echo "Fuzz target $target of $package"
  checked=0
  "$guard" "$work/checkgotest" <"$work/$n.json" || checked=$?
  [[ ! -s $work/$n.errors ]] || "$guard" cat "$work/$n.errors"
  status=$(cat "$work/$n.status") || status=unknown
  # checkgotest exits 2 when the target gave no result.
  if [[ $status == 0 && $checked -eq 0 ]]; then
    passed=$((passed + 1))
  elif [[ $checked -eq 2 ]] ||
    jq -es 'any(.[]; .Action == "build-fail")' "$work/$n.json" >/dev/null; then
    incomplete=$((incomplete + 1))
    echo "::error title=Fuzzing::$target of $package did not complete; go test exited $status."
  else
    failed=$((failed + 1))
    report_failure "$package" "$target" "$work/$n.json"
  fi
done
echo "Fuzzing $count targets: $passed passed, $failed failed, $incomplete did not complete"
((failed == 0)) || exit 1
((incomplete == 0)) || exit 2
