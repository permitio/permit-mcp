#!/usr/bin/env bash
# release-publish.sh signs and publishes the files that release-build.sh made.
#
#   release-publish.sh sign <tag> <directory>     signs checksums.txt with the identity of the
#                                                 workflow, into checksums.txt.sigstore.json
#   release-publish.sh publish <tag> <directory>  puts all files into a draft on GitHub, reads it
#                                                 back, and publishes it as the last step
#
# A second run of publish goes on with the draft of the first. A release that is public never
# changes: it passes when its archives are these ones. Nothing is ever deleted.
#
# It reads GITHUB_REPOSITORY, GITHUB_SHA and BUILT_CHECKSUMS, the sha256 of checksums.txt that
# release-build.sh gave: another job of the run can replace the files, and not that hash. sign needs
# cosign (.github/scripts/fetch-tool.sh) and a job with id-token: write; publish needs gh, jq and a
# GH_TOKEN that may write contents.
#
# Exit codes: 0 when it is done; 1 when the files, the tag or a release on GitHub are not as they
# have to be; 2 when a step could not run.
set -euo pipefail
export LC_ALL=C

fail() {
  echo "::error title=Release::Publishing the release could not run: $*"
  exit 2
}

finding() {
  echo "::error title=Release::$*"
  exit 1
}

[[ $# -eq 3 && ($1 == sign || $1 == publish) ]] ||
  fail "usage: release-publish.sh sign|publish <tag> <directory>"
command=$1 tag=$2 files=$3
: "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}"
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
scripts=$root/.github/scripts
cosign=$root/bin/cosign
version=$("$scripts/release-check.sh" version "$tag")
bundle=checksums.txt.sigstore.json
work=$(mktemp -d "${TMPDIR:-/tmp}/release-publish.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
if command -v sha256sum >/dev/null 2>&1; then
  sum=(sha256sum)
else
  sum=(shasum -a 256)
fi

archives() {
  printf "permit-mcp_${version}_%s\n" darwin_amd64.tar.gz darwin_arm64.tar.gz linux_amd64.tar.gz \
    linux_arm64.tar.gz windows_amd64.zip windows_arm64.zip
}

# hashes prints the sha256 of each file that a list names, and fails when one cannot be read.
hashes() {
  (cd "$files" && while IFS= read -r name; do "${sum[@]}" "$name" || exit 1; done <"$1")
}

# check_files checks that the directory holds the files of a release and those that the arguments
# name, and nothing else, and that checksums.txt is that of the archives and the SBOM, and the one
# that release-build.sh wrote.
check_files() {
  { archives && echo sbom.cdx.json; } | sort >"$work/listed"
  { cat "$work/listed" && printf '%s\n' checksums.txt "$@"; } | sort >"$work/expected"
  (cd "$files" && find . -mindepth 1 | sed 's|^\./||' | sort) >"$work/found" ||
    fail "there is no directory $files"
  cmp -s "$work/expected" "$work/found" ||
    finding "$files does not hold the files of the release, or it holds more than those."
  hashes "$work/listed" >"$work/checksums" || fail "hashing the files failed"
  cmp -s "$work/checksums" "$files/checksums.txt" ||
    finding "checksums.txt is not that of the files of the release."
  [[ $("${sum[@]}" <"$files/checksums.txt") == "${BUILT_CHECKSUMS:-none} "* ]] ||
    finding "These are not the files that release-build made. Find out which job of the run" \
      "replaced its artifact."
}

sign() {
  # Without the identity of a job, cosign would open a browser to sign in, and publish the email
  # address of the person in the transparency log.
  [[ ${GITHUB_ACTIONS:-} == true && -n ${ACTIONS_ID_TOKEN_REQUEST_URL:-} &&
    -n ${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-} ]] ||
    fail "signing runs only in a GitHub Actions job with id-token: write"
  [[ -x $cosign ]] || fail "run .github/scripts/fetch-tool.sh cosign first"
  check_files
  "$scripts/guard.sh" "$cosign" sign-blob --yes --oidc-provider github-actions \
    --bundle "$files/$bundle" "$files/checksums.txt" || fail "signing checksums.txt failed"
  "$scripts/guard.sh" "$cosign" verify-blob --bundle "$files/$bundle" \
    --certificate-identity \
    "https://github.com/$GITHUB_REPOSITORY/.github/workflows/ci.yml@refs/tags/$tag" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-github-workflow-sha "$GITHUB_SHA" "$files/checksums.txt" ||
    finding "The signature of checksums.txt does not verify for this workflow, tag and commit."
  echo "checksums.txt of $tag is signed"
}

# github calls GitHub's API and leaves the answer in $work/answer.
github() {
  gh api "$@" >"$work/answer" 2>"$work/error" || {
    "$scripts/guard.sh" cat "$work/error"
    return 1
  }
}

# digests prints the name and the sha256 of each file of the release in a file, sorted. One that did
# not arrive as a whole has the digest "none".
digests() {
  jq -r '.assets[] | "\(.name) \(if .state == "uploaded" then .digest else null end // "none")"' \
    "$1" | sort
}

publish() {
  local releases=repos/$GITHUB_REPOSITORY/releases id prerelease=false latest=false count
  [[ $tag != *-* ]] || prerelease=true
  check_files "$bundle"
  hashes "$work/expected" | awk '{ print $2 " sha256:" $1 }' >"$work/ours" ||
    fail "hashing the files failed"

  github "repos/$GITHUB_REPOSITORY/commits/tags/$tag" || fail "the tag could not be read"
  [[ $(jq -r .sha "$work/answer") == "$GITHUB_SHA" ]] ||
    finding "The tag $tag no longer names the commit of this run."

  # The list has the drafts too, which GitHub shows by their tag to nobody.
  github --paginate "$releases?per_page=100" || fail "the releases could not be read"
  jq -es --arg tag "$tag" '[.[][] | select(.tag_name == $tag)]' "$work/answer" >"$work/there" ||
    fail "the releases could not be read"
  count=$(jq length "$work/there")
  [[ $count -le 1 ]] || finding "GitHub has more than one release for $tag. Delete the drafts that" \
    "are not wanted on the page of the releases, and run the failed jobs again."

  if [[ $count -eq 1 ]] && jq -e '.[0].draft == false' "$work/there" >/dev/null; then
    # The SBOM and the signature differ in each run, the archives do not. release-verify.sh checks
    # the public files themselves.
    jq '.[0]' "$work/there" >"$work/public"
    digests "$work/public" >"$work/theirs"
    if ! diff <(cut -d' ' -f1 "$work/ours") <(cut -d' ' -f1 "$work/theirs") >/dev/null ||
      ! diff <(grep '^permit-mcp_' "$work/ours") <(grep '^permit-mcp_' "$work/theirs") \
        >/dev/null; then
      finding "$tag is public with other files than those of this run, and a public version cannot" \
        "change. Find out where they came from, and release the next patch version."
    fi
    echo "$tag is public already, with the archives of this run: nothing to do"
    return
  fi

  if [[ $count -eq 0 ]]; then
    github -X POST "$releases" -f "tag_name=$tag" -f "name=$tag" -F draft=true \
      -F "prerelease=$prerelease" -f "body=Each file is covered by \`checksums.txt\`, which is \
signed. [Verifying a release](https://github.com/$GITHUB_REPOSITORY/blob/$tag/README.md\
#verifying-a-release) says how to check them." || fail "the draft could not be made"
    id=$(jq -er .id "$work/answer") || fail "GitHub gave the draft no id"
  else
    id=$(jq -er '.[0].id' "$work/there") || fail "GitHub gave the draft no id"
  fi
  # Nobody but those who can write to the repository sees a draft, so its files may be replaced.
  (cd "$files" && "$scripts/guard.sh" gh release upload "$tag" --clobber \
    --repo "$GITHUB_REPOSITORY" -- ./*) || fail "uploading failed. Run the failed jobs again"

  github "$releases/$id" || fail "the draft could not be read"
  digests "$work/answer" >"$work/theirs" || fail "the draft could not be read"
  if ! diff "$work/ours" "$work/theirs" >"$work/differs"; then
    "$scripts/guard.sh" cat "$work/differs"
    finding "The draft of $tag does not hold the files of this run alone. The release is not" \
      "public yet, but its image is. Delete the draft and run the failed jobs again."
  fi
  if [[ $prerelease == false ]]; then
    # Another version may have become public since this one was tagged, or a moment ago.
    github --paginate "$releases?per_page=100" || fail "the releases could not be read"
    latest=$(jq -rs --arg tag "$tag" 'def parts: ltrimstr("v") | split(".") | map(tonumber);
      [.[][] | select(.draft == false and .prerelease == false) | .tag_name
        | select(test("^v2[.][0-9]+[.][0-9]+$"))] | all(parts < ($tag | parts))' \
      "$work/answer") || fail "the releases could not be read"
  fi
  github -X PATCH "$releases/$id" -F draft=false -F "prerelease=$prerelease" \
    -f "make_latest=$latest" || fail "the draft could not be published. Run the failed jobs again"
  jq -e '.draft == false' "$work/answer" >/dev/null || fail "GitHub did not publish the draft"
  echo "Published $tag" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
}

"$command"
