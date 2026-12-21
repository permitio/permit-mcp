#!/usr/bin/env bash
# golangci.sh checks .golangci.yml, and the format and the lint of every Go module, with the
# golangci-lint that tools/binaries.lock pins (.github/scripts/fetch-tool.sh golangci-lint).
#
# Exit codes: 0 when nothing is found; 1 on a finding; 2 when golangci-lint is not installed or is
# not the pinned version.
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
bin=$root/bin/golangci-lint
want=$(awk '$0 == "[golangci-lint]" { found = 1 } found && $1 == "version" { print $3; exit }' \
  "$root/tools/binaries.lock")
if [[ ! -x $bin || $("$bin" version --short) != "$want" ]]; then
  echo "golangci.sh: bin/golangci-lint $want is not installed; run" \
    ".github/scripts/fetch-tool.sh golangci-lint" >&2
  exit 2
fi
status=0
cd "$root"
"$bin" config verify || status=1
for module in . tools; do
  cd "$root/$module"
  "$bin" fmt --diff || status=1
  "$bin" run ./... || status=1
done
exit "$status"
