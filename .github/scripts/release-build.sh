#!/usr/bin/env bash
# release-build.sh <tag> <directory> builds the files of a release into a new directory:
#   permit-mcp_<version>_<os>_<arch>.tar.gz, and .zip for Windows, for linux, darwin and windows on
#                   amd64 and arm64, each with the server, LICENSE and README.md. The same commit
#                   and tag give the same archives;
#   sbom.cdx.json   the Go modules of the six programs, in CycloneDX;
#   checksums.txt   the sha256 of each of them, as sha256sum writes it.
# The go command stamps the version from the tag, so the checkout must be the commit of the tag, with
# no change. No program that it builds runs here, as the code of a dependency could change the files
# before they are hashed: check-image.sh and release-verify.sh run it. It needs Go, jq and, from
# .github/scripts/fetch-tool.sh, trivy, and publishes nothing. In GitHub Actions, the output
# checksums is the sha256 of checksums.txt.
#
# Exit codes: 0 when the files are there; 1 when the tag or the version of a program is wrong; 2 when
# a step could not run.
set -euo pipefail
# The order of the files is that of their bytes on every computer.
export LC_ALL=C

fail() {
  echo "::error title=Release::The build of the release could not run: $*"
  exit 2
}

finding() {
  echo "::error title=Release::$*"
  exit 1
}

[[ $# -eq 2 && -n $2 ]] || fail "usage: release-build.sh <tag> <directory>"
tag=$1
target=$2
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
scripts=$root/.github/scripts
version=$("$scripts/release-check.sh" version "$tag")
trivy=$root/bin/trivy
[[ -x $trivy ]] || fail "run .github/scripts/fetch-tool.sh trivy first"
[[ ! -e $target ]] || fail "$target exists already"
work=$(mktemp -d "${TMPDIR:-/tmp}/release-build.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/programs" "$work/files"

toolchain=$(go -C "$root" mod edit -json | jq -er .Toolchain) || fail "go.mod names no toolchain"
commit_time=$(git -C "$root" log -1 --format=%ct) || fail "this is not a checkout"
# With the toolchain of go.mod, as the compressor of another Go can make other archives.
GOTOOLCHAIN=$toolchain "$scripts/guard.sh" go -C "$root/tools" build -o "$work/archive" \
  ./cmd/archive || fail "building tools/cmd/archive failed"

# Everything is built outside of the checkout, as a new file in it would mark the version as +dirty.
platforms=(darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64)
: >"$work/wanted"
for platform in "${platforms[@]}"; do
  os=${platform%/*} arch=${platform#*/}
  name=permit-mcp_${version}_${os}_$arch
  program=$name/permit-mcp
  [[ $os != windows ]] || program+=.exe
  # As image.sh builds the server of the image.
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOAMD64=v1 GOARM64=v8.0 GOTOOLCHAIN=$toolchain \
    GOWORK=off GOFLAGS=-mod=readonly "$scripts/guard.sh" go -C "$root" build -trimpath \
    -buildvcs=true -ldflags=-s -o "$work/programs/$program" ./cmd/permit-mcp ||
    fail "building for $platform failed"
  go version -m "$work/programs/$program" >"$work/info" || fail "reading $name failed"
  # The lines are "mod <module> <version>" and "dep <module> <version> <hash>".
  stamped=$(awk '$1 == "mod" { print $3 }' "$work/info")
  [[ $stamped == "$tag" ]] ||
    finding "The program for $platform carries the version ${stamped:-of nothing}, not $tag. The" \
      "checkout must be the commit of the tag, unchanged, with no higher version on it."
  printf '%s\n' "$program" >>"$work/wanted"
  awk '$1 == "dep" { print "pkg:golang/" $2 "@" $3 }' "$work/info" >>"$work/wanted"
  extension=tar.gz
  [[ $os != windows ]] || extension=zip
  "$work/archive" "$work/files/$name.$extension" "$commit_time" "$work/programs/$program" \
    "$root/LICENSE" "$root/README.md" || fail "packing $name failed"
done

# Trivy names the SBOM after the path that it scans, so it gets a relative one, and the release then
# gives it its own name.
(cd "$work/programs" && "$scripts/guard.sh" "$trivy" rootfs --config /dev/null --quiet \
  --offline-scan --skip-db-update --format cyclonedx --output "$work/sbom.json" .) ||
  fail "writing the SBOM failed"
jq --arg version "$tag" '.metadata.component += {name: "permit-mcp", version: $version}' \
  "$work/sbom.json" >"$work/files/sbom.cdx.json" || fail "the SBOM is not JSON"
jq -r '.components[]? | if .type == "application" then .name else .purl end' \
  "$work/files/sbom.cdx.json" | sort -u >"$work/listed"
grep -q '^pkg:golang/' "$work/wanted" || fail "the programs name no module"
lacks=$(sort -u "$work/wanted" | comm -23 - "$work/listed")
if [[ -n $lacks ]]; then
  "$scripts/guard.sh" printf '%s\n' "$lacks"
  fail "the SBOM lacks a program or a module"
fi

if command -v sha256sum >/dev/null 2>&1; then
  sum=(sha256sum)
else
  sum=(shasum -a 256)
fi
(cd "$work/files" && "${sum[@]}" -- *) >"$work/checksums.txt" || fail "writing the checksums failed"
# The job that publishes takes the hash from here, as other jobs can replace the files of the run.
hash=$("${sum[@]}" <"$work/checksums.txt") || fail "writing the checksums failed"
mv "$work/checksums.txt" "$work/files/checksums.txt"
if ! mkdir -p "$(dirname -- "$target")" || ! mv "$work/files" "$target"; then
  fail "writing $target failed"
fi
echo "checksums=${hash%% *}" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "Built the files of $tag:"
cat "$target/checksums.txt"
