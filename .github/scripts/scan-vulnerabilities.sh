#!/usr/bin/env bash
# scan-vulnerabilities.sh scans the dependencies of this repository for known vulnerabilities:
#   - govulncheck, which tools/go.mod pins, on every Go module: a vulnerable function that the code
#     calls is a finding, whatever its severity, the standard library included;
#   - Trivy, which tools/binaries.lock pins (.github/scripts/fetch-tool.sh trivy), on every go.mod
#     and pnpm lockfile that git tracks: a HIGH or CRITICAL vulnerability with a fix is a finding.
# Trivy reads copies of the manifests, and no configuration or ignore file.
#
# The step outputs `called`, `high` and `critical` are the numbers of findings.
#
# Exit codes: 0 when nothing is found; 1 on a finding; 2 when a scan did not complete, which
# includes a report that leaves out a manifest.
set -euo pipefail

fail() {
  echo "::error title=Vulnerability scan::The scan did not complete: $*"
  exit 2
}

[[ $# -eq 0 ]] || fail "usage: scan-vulnerabilities.sh"
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
trivy=$root/bin/trivy
[[ -x $trivy ]] || fail "run .github/scripts/fetch-tool.sh trivy first"
work=$(mktemp -d "${TMPDIR:-/tmp}/scan-vulnerabilities.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
cd "$root"
git ls-files -- go.mod '*/go.mod' go.sum '*/go.sum' '*pnpm-lock.yaml' >"$work/manifests"
grep -qx go.mod "$work/manifests" || fail "git lists no go.mod"

go -C tools build -o "$work/govulncheck" golang.org/x/vuln/cmd/govulncheck ||
  fail "building govulncheck failed"
: >"$work/called"
while IFS= read -r manifest; do
  [[ $manifest == *go.mod ]] || continue
  module=$(dirname "$manifest")
  # With -format json, govulncheck exits 0 whatever it finds.
  (cd "$module" && "$work/govulncheck" -format json ./...) >"$work/govulncheck.json" ||
    fail "govulncheck failed on module $module"
  jq -es 'any(.[]; .config.scan_level == "symbol") and any(.[]; .SBOM.modules | length > 0)' \
    "$work/govulncheck.json" >/dev/null || fail "govulncheck did not scan module $module"
  jq -r --arg module "$module" 'select(.finding.trace[0].function != null) | .finding
    | "\($module): \(.osv) \(.trace[0].module) \(.trace[0].version // ""), fixed in "
      + (.fixed_version // "no release")' "$work/govulncheck.json" | sort -u >>"$work/called"
  echo "govulncheck scanned module $module"
done <"$work/manifests"

mkdir "$work/tree"
while IFS= read -r manifest; do
  mkdir -p "$work/tree/$(dirname "$manifest")"
  cp "$manifest" "$work/tree/$manifest"
done <"$work/manifests"
grep -v 'go\.sum$' "$work/manifests" | sort >"$work/expected"
"$trivy" fs --config /dev/null --ignorefile /dev/null --quiet --scanners vuln --include-dev-deps \
  --ignore-unfixed --severity HIGH,CRITICAL --list-all-pkgs --format json \
  --output "$work/trivy.json" "$work/tree" || fail "Trivy failed"
diff "$work/expected" <(jq -r '.Results[]? | select(.Packages | length > 0) | .Target' \
  "$work/trivy.json" | sort) >/dev/null || fail "Trivy did not scan every manifest"
jq -r '[.Results[] | .Target as $target | .Vulnerabilities[]? | "\(.Severity) \($target): "
  + "\(.VulnerabilityID) \(.PkgName) \(.InstalledVersion), fixed in \(.FixedVersion)"]
  | unique[]' "$work/trivy.json" >"$work/vulnerable"
echo "Trivy scanned $(tr '\n' ' ' <"$work/expected")"

# grep -c exits 1 when it counts 0 lines.
called=$(grep -c . "$work/called" || true)
high=$(grep -c '^HIGH ' "$work/vulnerable" || true)
critical=$(grep -c '^CRITICAL ' "$work/vulnerable" || true)
printf 'called=%d\nhigh=%d\ncritical=%d\n' "$called" "$high" "$critical" \
  >>"${GITHUB_OUTPUT:-/dev/null}"
echo "Vulnerabilities: $called called, $high high and $critical critical with a fix"
if ((called + high + critical > 0)); then
  "$root/.github/scripts/guard.sh" cat "$work/called" "$work/vulnerable"
  echo "::error title=Vulnerability scan::$called called, $high high and $critical critical with a" \
    "fix; the log lists them."
  exit 1
fi
