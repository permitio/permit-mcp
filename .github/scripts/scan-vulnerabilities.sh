#!/usr/bin/env bash
# scan-vulnerabilities.sh scans the dependencies of this repository for known vulnerabilities:
#   - govulncheck, which tools/go.mod pins, on every Go module: a vulnerable function that the code
#     calls counts, whatever its severity, the standard library included;
#   - Trivy, which tools/binaries.lock pins (.github/scripts/fetch-tool.sh trivy), on every go.mod
#     and pnpm lockfile that git tracks: a HIGH or CRITICAL vulnerability counts.
# scan-vulnerabilities.sh --image <tar> scans instead, with Trivy alone, an image that docker save
# wrote: the packages of its base and the Go modules of the server.
# It is a finding when a release fixes it. One without a fix is listed with a warning and does not
# fail the scan, as an update could not make it pass.
# Trivy reads copies of the manifests or the image, and no configuration or ignore file.
#
# The step outputs `called`, `high` and `critical` are the numbers of findings, and `unfixed` is that
# of the vulnerabilities without a fix.
#
# Exit codes: 0 when nothing is found; 1 on a finding; 2 when a scan did not complete, which
# includes a report that leaves out a manifest, or the base or the server of an image.
set -euo pipefail

fail() {
  echo "::error title=Vulnerability scan::The scan did not complete: $*"
  exit 2
}

image=''
if [[ $# -ne 0 ]]; then
  [[ $# -eq 2 && $1 == --image ]] || fail "usage: scan-vulnerabilities.sh [--image <tar>]"
  [[ -f $2 ]] || fail "there is no image at $2"
  image=$(CDPATH='' cd -- "$(dirname -- "$2")" && pwd)/$(basename -- "$2")
fi
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
trivy=$root/bin/trivy
[[ -x $trivy ]] || fail "run .github/scripts/fetch-tool.sh trivy first"
work=$(mktemp -d "${TMPDIR:-/tmp}/scan-vulnerabilities.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
cd "$root"
: >"$work/vulnerable"

# findings appends a line for each vulnerability in a report of Trivy.
findings() {
  jq -r '[.Results[] | .Target as $target | .Vulnerabilities[]? | "\(.Severity) \($target): "
    + "\(.VulnerabilityID) \(.PkgName) \(.InstalledVersion), "
    + if (.FixedVersion // "") == "" then "no fix yet" else "fixed in \(.FixedVersion)" end]
    | unique[]' "$1" >>"$work/vulnerable"
}
trivy_flags=(--config /dev/null --ignorefile /dev/null --quiet --scanners vuln
  --severity 'HIGH,CRITICAL' --list-all-pkgs --format json)

# report prints the counts and the findings, and exits 1 when one of them has a fix.
report() {
  # grep exits 1 when it finds no line.
  grep ', no fix yet$' "$work/vulnerable" >"$work/unfixed" || true
  grep -v ', no fix yet$' "$work/vulnerable" >"$work/fixable" || true
  called=$(grep -c '^CALLED ' "$work/fixable" || true)
  high=$(grep -c '^HIGH ' "$work/fixable" || true)
  critical=$(grep -c '^CRITICAL ' "$work/fixable" || true)
  unfixed=$(grep -c . "$work/unfixed" || true)
  printf 'called=%d\nhigh=%d\ncritical=%d\nunfixed=%d\n' \
    "$called" "$high" "$critical" "$unfixed" \
    >>"${GITHUB_OUTPUT:-/dev/null}"
  echo "Vulnerabilities: $called called, $high high and $critical critical with a fix;" \
    "$unfixed without"
  if ((unfixed > 0)); then
    "$root/.github/scripts/guard.sh" cat "$work/unfixed"
    echo "::warning title=Vulnerability scan::$unfixed vulnerabilities have no fix yet; the log" \
      "lists them."
  fi
  if ((called + high + critical > 0)); then
    "$root/.github/scripts/guard.sh" cat "$work/fixable"
    echo "::error title=Vulnerability scan::$called called, $high high and $critical critical with a" \
      "fix; the log lists them."
    exit 1
  fi
}

if [[ -n $image ]]; then
  "$trivy" image "${trivy_flags[@]}" --output "$work/trivy.json" --input "$image" ||
    fail "Trivy failed"
  jq -e 'any(.Results[]?; .Class == "os-pkgs" and (.Packages | length) > 0)
    and any(.Results[]?; .Target == "usr/local/bin/permit-mcp" and (.Packages | length) > 0)' \
    "$work/trivy.json" >/dev/null || fail "Trivy did not scan the base and the server of the image"
  findings "$work/trivy.json"
  echo "Trivy scanned the packages of the base and the modules of the server"
  report
  exit 0
fi

git ls-files -- go.mod '*/go.mod' go.sum '*/go.sum' '*pnpm-lock.yaml' >"$work/manifests"
grep -qx go.mod "$work/manifests" || fail "git lists no go.mod"

go -C tools build -o "$work/govulncheck" golang.org/x/vuln/cmd/govulncheck ||
  fail "building govulncheck failed"
# govulncheck asks the go on PATH for its version outside the module, where an older go does not
# switch to the toolchain of go.mod and the standard library then fails to load.
goroot=$(go env GOROOT) || fail "go env failed"
while IFS= read -r manifest; do
  [[ $manifest == *go.mod ]] || continue
  module=$(dirname "$manifest")
  # With -format json, govulncheck exits 0 whatever it finds.
  (cd "$module" && PATH=$goroot/bin:$PATH "$work/govulncheck" -format json ./...) >"$work/govulncheck.json" ||
    fail "govulncheck failed on module $module"
  jq -es 'any(.[]; .config.scan_level == "symbol") and any(.[]; .SBOM.modules | length > 0)' \
    "$work/govulncheck.json" >/dev/null || fail "govulncheck did not scan module $module"
  jq -r --arg module "$module" 'select(.finding.trace[0].function != null) | .finding
    | "CALLED \($module): \(.osv) \(.trace[0].module) \(.trace[0].version // ""), "
      + if (.fixed_version // "") == "" then "no fix yet" else "fixed in \(.fixed_version)" end' \
    "$work/govulncheck.json" | sort -u >>"$work/vulnerable"
  echo "govulncheck scanned module $module"
done <"$work/manifests"

mkdir "$work/tree"
while IFS= read -r manifest; do
  mkdir -p "$work/tree/$(dirname "$manifest")"
  cp "$manifest" "$work/tree/$manifest"
done <"$work/manifests"
grep -v 'go\.sum$' "$work/manifests" | sort >"$work/expected"
"$trivy" fs "${trivy_flags[@]}" --include-dev-deps \
  --output "$work/trivy.json" "$work/tree" || fail "Trivy failed"
diff "$work/expected" <(jq -r '.Results[]? | select(.Packages | length > 0) | .Target' \
  "$work/trivy.json" | sort) >/dev/null || fail "Trivy did not scan every manifest"
findings "$work/trivy.json"
echo "Trivy scanned $(tr '\n' ' ' <"$work/expected")"
report
