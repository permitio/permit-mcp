#!/usr/bin/env bash
set -euo pipefail

# Do not emit arbitrary scanner data as runner commands or send it to Slack.
if ! counts=$(jq -er '
  select((.Results | map(.Target) | sort) ==
    ["ceiling/requirements.txt","floor/requirements.txt","workspace/pnpm-lock.yaml","workspace/uv.lock"])
  | select(all(.Results[]; (has("Vulnerabilities") | not) or (.Vulnerabilities | type == "array")))
  | [.Results[].Vulnerabilities[]?]
  | select(all(.[]; (.Severity == "HIGH" or .Severity == "CRITICAL")
      and (.VulnerabilityID | type == "string") and (.PkgName | type == "string")))
  | unique_by([.VulnerabilityID, .PkgName, .InstalledVersion])
  | [(map(select(.Severity == "HIGH")) | length), (map(select(.Severity == "CRITICAL")) | length)]
  | @tsv' "$1" 2>/dev/null); then
  echo "::error::Missing or malformed Trivy report"
  exit 2
fi
IFS=$'\t' read -r high critical <<<"$counts"
printf 'high=%d\ncritical=%d\n' "$high" "$critical" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "Fixable dependency findings ($high high, $critical critical)"
if ((high + critical > 0)); then
  jq -r '[.Results[].Vulnerabilities[]?] | unique_by([.PkgName,.VulnerabilityID,.InstalledVersion])[]
    | [.PkgName,.InstalledVersion,.VulnerabilityID,.FixedVersion]
    | map(tostring | gsub("[^A-Za-z0-9.+,_ -]"; "?")) | "  " + join(" ")' "$1"
  exit 1
fi
