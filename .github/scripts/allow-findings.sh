#!/usr/bin/env bash
# allow-findings.sh COMMAND [ARG...] runs a scan and passes when it completed, whatever it found. The
# scans here exit 1 on a finding and 2 when they did not complete; security.yml reports the findings
# to Slack.
#
# Exit codes: 0 when the scan exits 0 or 1; otherwise the scan's own.
set -euo pipefail

status=0
"$@" || status=$?
[[ $status -ne 1 ]] || status=0
exit "$status"
