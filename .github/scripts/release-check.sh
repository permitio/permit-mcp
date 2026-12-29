#!/usr/bin/env bash
# release-check.sh checks, before anything of a release is built, that the tag of the run may be
# released:
#   - it is v2.<minor>.<patch>, or that with a pre-release part, and names the commit checked out;
#   - that commit is on main;
#   - IMAGE_REPOSITORY, a variable of the repository, names an image in GitHub's registry, the only
#     one that the workflow signs in to;
#   - the environment release asks a reviewer, and no admin can go past them. GitHub makes an
#     environment that is missing when a job names it, and that one asks nobody. Whoever pushed the
#     tag cannot be that reviewer.
# It reads GITHUB_REF, GITHUB_REPOSITORY, IMAGE_REPOSITORY and origin/main in the checkout, and needs
# gh with GH_TOKEN.
#
# release-check.sh version <tag> prints the version of a tag, which has no v, and fails for a tag
# that is not a release of 2.x.
#
# Exit codes: 0 when all of that holds; 1 when it does not; 2 when it could not be checked.
set -euo pipefail

fail() {
  echo "::error title=Release::The check of the release could not run: $*" >&2
  exit 2
}

finding() {
  echo "::error title=Release::$*" >&2
  exit 1
}

# version prints the version of a tag. No text shows the tag before it matched.
version() {
  local number='(0|[1-9][0-9]*)' part='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
  [[ $1 =~ ^v2\.$number\.$number(-$part(\.$part)*)?$ ]] || finding "The tag is not a version of 2.x:" \
    "v2.<minor>.<patch>, or that with a pre-release part such as -rc.1."
  printf '%s\n' "${1#v}"
}

if [[ ${1:-} == version && $# -eq 2 ]]; then
  version "$2"
  exit
fi
[[ $# -eq 0 ]] || fail "usage: release-check.sh [version <tag>]"

: "${GITHUB_REF:?}" "${GITHUB_REPOSITORY:?}"
tag=${GITHUB_REF#refs/tags/}
version "$tag" >/dev/null
commit=$(git rev-parse --verify --quiet "refs/tags/$tag^{commit}") || fail "there is no tag $tag"
[[ $commit == "$(git rev-parse HEAD)" ]] || fail "the checkout is not the commit of $tag"
git rev-parse --verify --quiet refs/remotes/origin/main >/dev/null || fail "there is no origin/main"
git merge-base --is-ancestor "$commit" refs/remotes/origin/main ||
  finding "The commit of $tag is not on main."

# Stricter than image.sh, which takes any registry.
[[ ${IMAGE_REPOSITORY:-} =~ ^ghcr\.io(/[a-z0-9._-]+){2,}$ ]] ||
  finding "The variable IMAGE_REPOSITORY of this repository does not name an image in ghcr.io, the" \
    "registry that release-image signs in to, so the image of the release has nowhere to go."

work=$(mktemp -d "${TMPDIR:-/tmp}/release-check.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
if ! gh api "repos/$GITHUB_REPOSITORY/environments/release" >"$work/environment" 2>"$work/error"; then
  if grep -Fq '(HTTP 404)' "$work/error"; then
    finding "This repository has no environment release, whose reviewers approve a release."
  fi
  "$(dirname -- "${BASH_SOURCE[0]}")/guard.sh" cat "$work/error" >&2
  fail "GitHub did not show the environment release"
fi
jq -e '.name == "release" and (.protection_rules | type) == "array"' "$work/environment" \
  >/dev/null 2>&1 || fail "GitHub did not show the environment release"
jq -e 'any(.protection_rules[]; .type == "required_reviewers" and (.reviewers | length) > 0)' \
  "$work/environment" >/dev/null ||
  finding "The environment release asks no reviewer, so nobody would approve this release."
jq -e 'any(.protection_rules[]; .prevent_self_review == true)' "$work/environment" >/dev/null ||
  finding "Whoever pushed the tag can approve the release themselves. Turn on Prevent" \
    "self-review in the environment release."
jq -e '.can_admins_bypass | type == "boolean"' "$work/environment" >/dev/null ||
  fail "GitHub did not say whether admins can bypass the reviewers of the environment release"
jq -e '.can_admins_bypass == false' "$work/environment" >/dev/null ||
  finding "Admins can bypass the reviewers of the environment release. Turn that off."
echo "$tag may be released, once a reviewer approves it"
