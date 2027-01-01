#!/usr/bin/env bash
# release-verify.sh <tag> <image repository> gets a published release of 2.x as a user would, and
# checks it: that nobody can change the release any more, its nine files, the checksums, the
# signature of the checksums, the build provenance of each listed file, the version of the binary,
# and the image with its signature, platforms, SBOM, provenance, user and version. It downloads the
# files without a token, and runs nothing that it has not verified. It reads GITHUB_REPOSITORY and
# GITHUB_SHA, the commit of the tag, and needs curl, jq, gh, Docker and, from
# .github/scripts/fetch-tool.sh, cosign and buildx.
#
# release-verify.sh image <tag> <image repository> checks only that anyone can pull the image. The
# job that pushes it asks that before the rest of the release is published.
#
# gh reads the release and checks the provenance, with GH_TOKEN, which can only read. Without one,
# GitHub answers 60 calls an hour for an address, which runners can share, and gh verifies nothing.
#
# Exit codes: 0 when all of that holds; 1 when something is wrong with the release; 2 when a check
# could not run, such as for a network error, which says nothing of the release.
set -euo pipefail

fail() {
  echo "::error title=Release::The release could not be checked: $*" \
    "This says nothing of the release: run the job again." >&2
  exit 2
}

finding() {
  echo "::error title=Release::$* A published version cannot change: do not use it, say so in" \
    "its notes, set the version before it as the latest release, and release the next patch" \
    "version." >&2
  exit 1
}

only=''
if [[ $# -eq 3 && $1 == image ]]; then
  only=image
  shift
fi
[[ $# -eq 2 ]] || fail "usage: release-verify.sh [image] <tag> <image repository>."
tag=$1
image=$2
scripts=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
bin=$scripts/../../bin
guard=$scripts/guard.sh
version=$("$scripts/release-check.sh" version "$tag")
# The rule of image.sh for a repository.
[[ $image =~ ^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$ ]] ||
  fail "the image repository is not a registry and a path."
repository=${GITHUB_REPOSITORY:-}
commit=${GITHUB_SHA:-}
[[ -n $repository && $commit =~ ^[0-9a-f]{40}$ ]] ||
  fail "GITHUB_REPOSITORY and GITHUB_SHA do not name the repository and the commit."
for tool in cosign buildx; do
  [[ -x $bin/$tool ]] || fail "run .github/scripts/fetch-tool.sh $tool first."
done
for tool in curl jq gh docker tar; do
  command -v "$tool" >/dev/null || fail "$tool is missing."
done
if command -v sha256sum >/dev/null; then
  hasher=(sha256sum)
elif command -v shasum >/dev/null; then
  hasher=(shasum -a 256)
else
  fail "sha256sum and shasum are missing."
fi

identity=https://github.com/$repository/.github/workflows/ci.yml@refs/tags/$tag
issuer=https://token.actions.githubusercontent.com
signer=(--certificate-identity "$identity" --certificate-oidc-issuer "$issuer"
  --certificate-github-workflow-sha "$commit")

work=$(mktemp -d "${TMPDIR:-/tmp}/release-verify.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/files" "$work/unpacked" "$work/signed-out"
# With no registry in it, buildx would ask the credential store of a computer that has one.
echo '{"auths": {"signed-out.invalid": {}}}' >"$work/signed-out/config.json"

show() {
  "$guard" cat "$1" >&2
}

# get downloads <url> to <file>. It tries for a short while, as GitHub can lag behind the
# publication.
get() {
  curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --connect-timeout 20 --max-time 120 --retry 5 --retry-delay 5 --retry-all-errors \
    --output "$2" "$1" 2>"$work/error"
}

# must runs a verifier. It finds <finding> when the verifier says what <pattern> matches, and
# else could not run. It tries for a short while, as cosign says that there is no signature also
# when the registry did not answer it.
must() {
  local pattern=$1 found=$2 try
  shift 2
  for ((try = 1; ; try++)); do
    if "$@" >"$work/output" 2>&1; then
      return
    fi
    if [[ $try -ge 5 ]]; then
      show "$work/output"
      ! grep -Eq -- "$pattern" "$work/output" || finding "$found"
      fail "$1 gave no answer about it."
    fi
    sleep 5
  done
}

# read_tag sets digest to that of the image's tag, and returns 1 when there is no such tag. It reads
# as somebody who is not signed in, also in a job that is.
read_tag() {
  local try
  for ((try = 1; ; try++)); do
    if DOCKER_CONFIG=$work/signed-out "$bin/buildx" imagetools inspect \
      --format '{{.Manifest.Digest}}' "$image:$tag" >"$work/digest" 2>"$work/error"; then
      break
    fi
    if [[ $try -ge 5 ]]; then
      show "$work/error"
      ! grep -q ': not found$' "$work/error" || return 1
      ! grep -Eq ': (401 Unauthorized|403 Forbidden)$' "$work/error" ||
        fail "the registry shows $image:$tag only to those who sign in. An admin of the package" \
          "makes it public first, in its settings (Change visibility)."
      fail "the image $image:$tag could not be read."
    fi
    sleep 5
  done
  digest=$(cat "$work/digest")
  [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || fail "the registry gave no digest for $image:$tag."
}

if [[ $only == image ]]; then
  read_tag || fail "there is no $image:$tag."
  echo "$image:$tag is there for anyone, as $digest"
  exit
fi

# The release. By its tag, GitHub shows a published one only.
for ((try = 1; ; try++)); do
  if gh api "repos/$repository/releases/tags/$tag" >"$work/release.json" 2>"$work/error"; then
    break
  fi
  if [[ $try -ge 5 ]]; then
    show "$work/error"
    ! grep -Fq '(HTTP 404)' "$work/error" || finding "There is no published release of $tag."
    fail "GitHub did not show the release."
  fi
  sleep 5
done
# Some versions of jq take no input for a success.
if [[ ! -s $work/release.json ]] || ! jq -e --arg tag "$tag" '.tag_name == $tag
  and (.draft | type) == "boolean" and (.prerelease | type) == "boolean"
  and (.assets | type) == "array"' "$work/release.json" >/dev/null 2>&1; then
  fail "GitHub did not show the release."
fi
jq -e '.draft == false' "$work/release.json" >/dev/null || finding "The release is a draft."
pre=false
[[ $tag != *-* ]] || pre=true
jq -e --argjson pre "$pre" '.prerelease == $pre' "$work/release.json" >/dev/null ||
  finding "The release of $tag must be marked as a pre-release: $pre, and is not."
if ! jq -e '.immutable == true' "$work/release.json" >/dev/null; then
  echo "::error title=Release::The files and the tag of this release can still be changed, as" \
    "release immutability was off when it was published. Turn it on (Settings, General, Releases)," \
    "which changes nothing for this release, and release the next version." >&2
  exit 1
fi

# Its files: these nine and no other. The first seven are those that checksums.txt lists.
listed=()
for platform in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
  listed+=("permit-mcp_${version}_$platform.tar.gz")
done
listed+=("permit-mcp_${version}_windows_amd64.zip" "permit-mcp_${version}_windows_arm64.zip"
  sbom.cdx.json)
files=("${listed[@]}" checksums.txt checksums.txt.sigstore.json)
jq -r '.assets[].name' "$work/release.json" | LC_ALL=C sort >"$work/names"
if [[ $(cat "$work/names") != "$(printf '%s\n' "${files[@]}" | LC_ALL=C sort)" ]]; then
  show "$work/names"
  finding "The release does not hold exactly its nine files."
fi

for name in "${files[@]}"; do
  if ! get "https://github.com/$repository/releases/download/$tag/$name" "$work/files/$name"; then
    show "$work/error"
    fail "could not download $name."
  fi
done

# The checksums: the seven files, each once, and each as it is.
names=$(cut -c67- "$work/files/checksums.txt" | LC_ALL=C sort)
if [[ $names != "$(printf '%s\n' "${listed[@]}" | LC_ALL=C sort)" ]]; then
  show "$work/files/checksums.txt"
  finding "checksums.txt does not list the six archives and the SBOM, and them alone."
fi
for name in "${listed[@]}"; do
  got=$("${hasher[@]}" <"$work/files/$name") || fail "hashing $name failed."
  grep -Fxq -- "${got%% *}  $name" "$work/files/checksums.txt" ||
    finding "$name does not match its checksum."
done

must '^Error: (failed to verify|no matching|no signatures found|bundle does not)' \
  "The signature of checksums.txt is not that of the workflow at $tag and its commit." \
  "$bin/cosign" verify-blob --bundle "$work/files/checksums.txt.sigstore.json" "${signer[@]}" \
  "$work/files/checksums.txt"

for name in "${listed[@]}"; do
  must 'no attestations found|HTTP 404|^Error: (verifying with issuer|expected )|erification failed' \
    "The build provenance of $name is missing, or not of the workflow at $tag and its commit." \
    gh attestation verify "$work/files/$name" --repo "$repository" --cert-identity "$identity" \
    --cert-oidc-issuer "$issuer" --source-digest "$commit" --source-ref "refs/tags/$tag" \
    --deny-self-hosted-runners
done

# The binary for this machine, which is verified now.
case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "there is no binary to run on $(uname -s)." ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "there is no binary to run on $(uname -m)." ;;
esac
archive=permit-mcp_${version}_${os}_$arch.tar.gz
tar -xzf "$work/files/$archive" -C "$work/unpacked" permit-mcp ||
  finding "$archive holds no permit-mcp."
# With nothing of the job in its environment. The token of the job can only read what is public.
printed=$(env -i "$work/unpacked/permit-mcp" version 2>&1) ||
  finding "permit-mcp version failed for the binary of $archive."
if [[ $printed != "permit-mcp $tag" ]]; then
  "$guard" printf '%s\n' "$printed" >&2
  finding "The version of the binary of $archive is not $tag."
fi

# The image. The tag is read once; all that follows is of its digest.
read_tag || finding "The release has no image $image:$tag."
ref=$image@$digest

must '^Error: (failed to verify|no matching|no signatures found)' \
  "The signature of the image is not that of the workflow at $tag and its commit, or missing." \
  "$bin/cosign" verify "${signer[@]}" "$ref"

status=0
"$guard" "$scripts/image.sh" attested "$ref" >&2 || status=$?
[[ $status -ne 1 ]] ||
  finding "The image is not for linux/amd64 and linux/arm64, each with an SBOM and provenance."
[[ $status -eq 0 ]] || fail "the platforms of the image could not be read."

if ! "$bin/buildx" imagetools inspect --format '{{json .Image}}' "$ref" >"$work/image.json" \
  2>"$work/error" || [[ ! -s $work/image.json ]] ||
  ! jq -e '(."linux/amd64".config | type) == "object"
    and (."linux/arm64".config | type) == "object"' "$work/image.json" >/dev/null 2>&1; then
  show "$work/error"
  fail "the configuration of the image could not be read."
fi
for platform in linux/amd64 linux/arm64; do
  user=$(jq -r --arg platform "$platform" '.[$platform].config.User // ""' "$work/image.json")
  # The rule of check-image.sh: only a number can be told to be other than root.
  if [[ ! $user =~ ^[1-9][0-9]*(:[1-9][0-9]*)?$ ]]; then
    "$guard" printf '%s\n' "$user" >&2
    finding "The image for $platform runs as a user that is not a number other than root."
  fi
done

status=0
printed=$(docker run --rm --network none --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges "$ref" version 2>"$work/error") || status=$?
if [[ $status -ne 0 ]]; then
  show "$work/error"
  # 125: Docker could not run it, such as when it cannot pull.
  [[ $status -ne 125 ]] || fail "Docker could not run the image."
  finding "docker run <image> version failed."
fi
if [[ $printed != "permit-mcp $tag" ]]; then
  "$guard" printf '%s\n' "$printed" >&2
  finding "The version of the image is not $tag."
fi
echo "The published release $tag is verified, with the image $ref"
