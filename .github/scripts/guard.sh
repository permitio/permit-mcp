#!/usr/bin/env bash
# guard.sh COMMAND [ARG...] runs a command with GitHub's workflow commands stopped, so that text in
# its output, such as ::add-mask:: or ::error::, is shown and not run.
#
# Exit codes: the command's, or 2 when no command is given.
set -euo pipefail

if [[ $# -eq 0 ]]; then
  echo "usage: guard.sh COMMAND [ARG...]" >&2
  exit 2
fi
token=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
echo "::stop-commands::$token"
trap 'echo; echo "::$token::"' EXIT
"$@" 2>&1
