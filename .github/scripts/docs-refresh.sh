#!/usr/bin/env bash
# docs-refresh.sh makes a pull request of the new copy of the docs that docs-changes.sh staged. It
# runs in two parts, so that a GitHub App can make the token that can push after the scan. While
# there is no app, the job has such a token from its first step.
#
#   commit              commits the staged change, checks that no page is missing in the commit, and
#                       looks for secrets with docs-scan.sh.
#   push [DESCRIPTION]  pushes the commit to the branch ci/docs-refresh, and to nothing else. With
#                       DESCRIPTION, a file, it also opens the pull request, or updates the open
#                       one.
#   unchanged           is for a run without a change. It fails when the branch still has another
#                       text than main, as somebody could merge that.
#
# The scan comes before the push, as this repository is public, and as CI of release/v1 scans every
# branch. The branch starts anew from main each time. Nothing is pushed when somebody approved its
# open pull request, as the approval would stay for text that nobody read, or when somebody changed
# other files on the branch, such as a question whose answer moved. GitHub keeps the branch after a
# merge, so one that is where a merged or closed pull request left it is done with, whatever it has.
# A re-run starts from the main of the first run, so it stops when main has another copy by now.
#
# commit needs what docs-scan.sh needs. push and unchanged need gh, GITHUB_REPOSITORY, the remote
# origin with its remote-tracking branches, and GH_TOKEN. For push it has to write contents, and
# pull requests with DESCRIPTION. For unchanged it has to read pull requests. This script merges,
# closes and approves nothing.
#
# Exit codes: 0 when it is done; 1 on a secret, or when a person has to do something about the
# branch or its pull request, or to start a new run; 2 when it did not complete.
set -Eeuo pipefail

fail() {
  echo "::error title=Docs refresh::The refresh did not complete: $*"
  exit 2
}
trap 'fail "line $LINENO failed"' ERR

root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
guard=$root/.github/scripts/guard.sh
content=internal/docs/content
branch=ci/docs-refresh
work=$(mktemp -d "${TMPDIR:-/tmp}/docs-refresh.XXXXXX")
trap 'rm -rf -- "$work"' EXIT

commit() {
  local day pages committed
  cd -- "$root"
  ! git diff --cached --quiet || fail "nothing is staged"
  git diff --cached --quiet -- ":(exclude)$content" ||
    fail "a file outside of $content/ is staged"
  day=$(jq -er .date "$content/about.json")
  GIT_AUTHOR_NAME="github-actions[bot]" GIT_COMMITTER_NAME="github-actions[bot]" \
    GIT_AUTHOR_EMAIL="41898282+github-actions[bot]@users.noreply.github.com" \
    GIT_COMMITTER_EMAIL="41898282+github-actions[bot]@users.noreply.github.com" \
    git commit --quiet --message "Update the copy of the docs to $day"

  # git add skips a page without an error when .gitignore has a pattern for its name.
  pages=$(git show "HEAD:$content/about.json" | jq -er .pages)
  committed=$(git ls-tree -r --name-only HEAD -- "$content" | sed -n '/\.md$/p' | wc -l)
  [[ $committed -eq $pages ]] ||
    fail "the commit has $((committed)) pages, and about.json says $pages"
  .github/scripts/docs-scan.sh HEAD^ || exit $?
}

# look <commit> stops when main has another copy of the docs than <commit>, where this run started.
# It sets `seen` to the commit of the branch, `number` to that of its open pull request, `approved`
# to true when somebody approved that, and `in_use` to true unless the branch is not there or done
# with.
look() {
  local pull
  [[ -n ${GH_TOKEN:-} ]] || fail "GH_TOKEN is not set"
  [[ -n $repo ]] || fail "GITHUB_REPOSITORY is not set"
  # In a re-run, actions/checkout sets origin/main to the commit of the first run too.
  git -C "$root" fetch --quiet origin refs/heads/main || fail "main could not be fetched"
  if ! git -C "$root" diff --quiet "$1" FETCH_HEAD -- "$content"; then
    echo "::error title=Docs refresh::Nothing was pushed, as main has another copy of the docs by" \
      "now. Start a new run with Run workflow, as a re-run starts from the old one."
    exit 1
  fi
  gh pr list --repo "$repo" --head "$branch" --base main --state all --limit 1000 \
    --json number,state,headRefOid,isCrossRepository,reviewDecision,latestReviews \
    >"$work/all.json" ||
    fail "the pull requests could not be listed"
  # A fork can have a branch of the same name.
  jq 'map(select(.isCrossRepository | not))' "$work/all.json" >"$work/pulls.json"
  pull=$(jq -c 'map(select(.state == "OPEN"))[0] // {}' "$work/pulls.json")
  number=$(jq -r '.number // empty' <<<"$pull")
  # The decision hides an approval while somebody else asks for changes.
  approved=$(jq 'any(.reviewDecision, .latestReviews[]?.state; . == "APPROVED")' <<<"$pull")
  seen=$(git -C "$root" for-each-ref --format='%(objectname)' "refs/remotes/origin/$branch")
  in_use=$(jq --arg seen "$seen" --arg number "$number" \
    '$seen != "" and ($number != "" or all(.[]; .headRefOid != $seen))' "$work/pulls.json")
}

push() {
  local description=$1 repo=${GITHUB_REPOSITORY:-} number approved seen in_use title
  [[ -z $description || -f $description ]] || fail "there is no file $description"
  [[ -z $description || $description == /* ]] || description=$PWD/$description
  cd -- "$root"
  look HEAD^
  if [[ $approved == true ]]; then
    echo "::error title=Docs refresh::Nothing was pushed, as somebody approved pull request" \
      "$number already. Merge or close it, and start a new run."
    exit 1
  fi
  if [[ $in_use == true ]]; then
    git diff --name-only "refs/remotes/origin/main...$seen" -- ":(exclude)$content" >"$work/others"
    if [[ -s $work/others ]]; then
      "$guard" cat "$work/others"
      if [[ -n $number ]]; then
        echo "::error title=Docs refresh::Nothing was pushed, as pull request $number also" \
          "changes the files in the log above. Merge or close it, and start a new run."
      else
        echo "::error title=Docs refresh::Nothing was pushed, as the branch $branch also" \
          "changes the files in the log above. Open a pull request with it and merge that, or" \
          "delete the branch, and start a new run."
      fi
      exit 1
    fi
  fi
  gh auth setup-git || fail "git got no access to GitHub"

  # The branch has to be as it was seen, or not be there.
  "$guard" git push --quiet --force-with-lease="refs/heads/$branch:$seen" origin \
    "HEAD:refs/heads/$branch" || fail "the branch $branch could not be pushed"
  echo "Pushed the branch $branch."
  [[ -n $description ]] || return 0
  title=$(git log -1 --format=%s)
  if [[ -n $number ]]; then
    gh api --method PATCH "repos/$repo/pulls/$number" -f "title=$title" -F "body=@$description" \
      --silent || fail "pull request $number could not be updated"
    echo "The refresh updated pull request $number."
  else
    number=$(gh api --method POST "repos/$repo/pulls" -f "title=$title" -f "head=$branch" \
      -f base=main -F "body=@$description" --jq .number) ||
      fail "the pull request could not be opened"
    echo "The refresh opened pull request $number."
  fi
}

unchanged() {
  local repo=${GITHUB_REPOSITORY:-} number approved seen in_use
  look HEAD
  # The same text can come to main another way. about.json differs then, as it has the day.
  if [[ $in_use != true ]] || git -C "$root" diff --quiet HEAD "$seen" -- "$content/*.md"; then
    echo "The branch $branch has no text of the docs that is left to merge."
  elif [[ -n $number ]]; then
    echo "::error title=Docs refresh::The docs are as on main again, and pull request $number" \
      "still has another text. Close pull request $number."
    exit 1
  else
    echo "::error title=Docs refresh::The docs are as on main again, and the branch $branch still" \
      "has another text. Delete the branch $branch."
    exit 1
  fi
}

case "$#:${1:-}" in
1:commit) commit ;;
1:push) push "" ;;
1:unchanged) unchanged ;;
2:push)
  [[ -n $2 ]] || fail "usage: docs-refresh.sh push DESCRIPTION"
  push "$2"
  ;;
*) fail "usage: docs-refresh.sh commit | push [DESCRIPTION] | unchanged" ;;
esac
