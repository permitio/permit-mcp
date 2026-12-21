#!/usr/bin/env bash
# test-slack.sh runs the tests of the TypeScript in this directory and checks that they did their
# work, as `node --test` also passes when it finds no test or skips them all. It is the test script
# of package.json.
#
# Exit codes: 0 when every test ran and passed; 1 when one failed, or is marked skip or todo; 2 when
# no test ran, or a file holds none.
set -euo pipefail

cd "$(dirname -- "${BASH_SOURCE[0]}")"
work=$(mktemp -d "${TMPDIR:-/tmp}/test-slack.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
status=0
./guard.sh node --test --test-reporter=spec --test-reporter-destination=stdout \
  --test-reporter=tap "--test-reporter-destination=$work/report.tap" './*.test.ts' || status=$?
if [[ $status -ne 0 ]]; then
  echo "::error title=Slack scripts::node --test exited $status."
  exit 1
fi
# The summary does not count a skipped suite; its result line has the mark. Node escapes a # in a
# test's name.
if grep -E '^ *(not )?ok [0-9]+ .* # (SKIP|TODO)' "$work/report.tap" >"$work/marked"; then
  ./guard.sh cat "$work/marked"
  echo "::error title=Slack scripts::$(grep -c . "$work/marked") tests are marked skip or todo."
  exit 1
fi
# Node reports a file without tests as one passed test that has the file's name.
if ! grep -Eq '^# tests [1-9][0-9]*$' "$work/report.tap" ||
  grep -Eq '^# Subtest: .*\.test\.ts$' "$work/report.tap"; then
  echo "::error title=Slack scripts::No test ran, or a file holds none."
  exit 2
fi
