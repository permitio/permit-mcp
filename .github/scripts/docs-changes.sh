#!/usr/bin/env bash
# docs-changes.sh CONTENT DESCRIPTION replaces the copy of the docs in internal/docs/content/ with
# the one in the folder CONTENT, which tools/cmd/docstext wrote, and stages it. It writes what
# changed to the new file DESCRIPTION, for the reviewer. The checkout and DESCRIPTION stay as they
# were when only about.json differs, as that has the day of the download. The step output `changed`
# is true or false.
#
# CONTENT is not trusted. It is refused when it has a file that is no page, when about.json does not
# match the pages, and when too many of the pages of HEAD are gone. Then nothing is changed.
# DESCRIPTION is Markdown that GitHub shows: of a text of the docs it has only an excerpt in code,
# without the characters that could end the code, mention somebody or name a ticket. An excerpt can
# have a secret, so show DESCRIPTION only after docs-scan.sh.
#
# Exit codes: 0 when the copies were compared; 1 when the new one is refused; 2 when the script did
# not complete.
set -Eeuo pipefail
# Names are compared and sorted by their bytes, and A-Z has the letters of ASCII alone.
export LC_ALL=C

fail() {
  echo "::error title=Docs refresh::The copies of the docs were not compared: $*"
  exit 2
}
refuse() {
  echo "::error title=Docs refresh::The new copy of the docs is refused: $*"
  exit 1
}
trap 'fail "line $LINENO failed"' ERR

[[ $# -eq 2 && -n $1 && -n $2 ]] || fail "usage: docs-changes.sh CONTENT DESCRIPTION"
[[ -d $1 ]] || fail "there is no folder $1"
new=$(CDPATH='' cd -- "$1" && pwd)
description=$2
[[ $description == /* ]] || description=$PWD/$description
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd -- "$root"
guard=.github/scripts/guard.sh
content=internal/docs/content
tab=$'\t'
work=$(mktemp -d "${TMPDIR:-/tmp}/docs-changes.XXXXXX")
trap 'rm -rf -- "$work"' EXIT

[[ -z $(git status --porcelain --ignored -- "$content") ]] || fail "$content has changes"
jq -er '.operations[].id' internal/catalog/permit-api.json >"$work/known" ||
  fail "the catalog could not be read"

# day_of <pages> <about.json> prints the day of a copy, and fails unless the file has the form that
# docstext gives it, with that number of pages.
day_of() {
  jq -ers --argjson pages "$1" '
    select(length == 1) | .[0] | select(keys == ["date", "pages"] and .pages == $pages) | .date
    | select(test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}\\z"))' "$2" 2>/dev/null
}

git ls-tree -r --name-only HEAD -- "$content" | sed -n "s|^$content/\(.*\)\.md\$|\1|p" |
  sort >"$work/before"
# Without the file, it is empty, which day_of refuses.
git show "HEAD:$content/about.json" >"$work/about.json" 2>/dev/null || true
before=$(($(wc -l <"$work/before")))
old_day=$(day_of "$before" "$work/about.json") || fail "HEAD has no copy of the docs that is whole"

# The name of a page is a path of the site, so this also keeps line breaks and links out.
(cd -- "$new" && find . -mindepth 1 \( -name '[!A-Za-z0-9]*' -o -name '*[!A-Za-z0-9._-]*' -o \
  ! -type d ! -type f -o -type f ! -name '*.md' ! -path ./about.json \) -print) >"$work/strange"
if [[ -s $work/strange ]]; then
  "$guard" cat "$work/strange"
  refuse "the files in the log above are no pages of the docs"
fi
(cd -- "$new" && find . -type f -name '*.md') | sed 's|^\./||; s|\.md$||' | sort >"$work/after"
after=$(($(wc -l <"$work/after")))
new_day=$(day_of "$after" "$new/about.json") || refuse "about.json does not match the $after pages"

# How many percent of the pages can be gone. TestDocsGone keeps it.
most=5
comm -23 "$work/before" "$work/after" >"$work/gone"
comm -13 "$work/before" "$work/after" >"$work/new"
gone=$(($(wc -l <"$work/gone")))
[[ $((gone * 100)) -le $((before * most)) ]] ||
  refuse "$gone of $before pages are gone, more than $most%"

# The license of the docs stays. --force, as .gitignore can have a pattern for the name of a page.
find "$content" -type f -name '*.md' -delete
cp -R -- "$new/." "$content/"
git add --all --force -- "$content/*.md" "$content/about.json"
# changes <option...> compares the pages. Text of the docs can look like anything, also like a
# binary file.
changes() {
  git diff --cached --no-ext-diff --no-color --no-renames --text --src-prefix=a/ --dst-prefix=b/ \
    "$@" HEAD -- "$content/*.md"
}
if changes --quiet; then
  git restore --source=HEAD --staged --worktree -- "$content/about.json"
  echo "changed=false" >>"${GITHUB_OUTPUT:-/dev/null}"
  echo "The docs did not change since $old_day."
  exit 0
fi

# to_page turns the name of a file, which each line starts with and a tab ends, into the path of its
# page.
to_page() {
  sed "s|^$content/||; s|\.md$tab|/$tab|; s|^|/|; s|^/index/$tab|/$tab|"
}

changes --diff-filter=M --numstat | awk -F '\t' '{ print $1 + $2 "\t" $3 "\t+" $1 " -" $2 }' |
  sort -t "$tab" -k1,1nr -k2,2 | cut -f 2,3 | to_page >"$work/changed"

# The wordings are common ones that were not in the docs when this was written. What the docs say
# about agents, such as "the agent must", is left out. They are also looked for without the marks of
# Markdown, as in "Do **not** tell the user", and with a space for all that is not ASCII. Each one
# gets an excerpt, which starts a little before it, as a whole paragraph is one line.
changes --unified=0 | tr '\000' '\001' | awk -v prefix="+++ b/$content/" '
  function count(text, n) {
    for (n = 0; match(tolower(text), wording); n++) text = substr(text, RSTART + RLENGTH)
    return n
  }
  BEGIN {
    ai = "(ai|llm|language model|assistant|agent|bot)"
    order = "(instruction|prompt|rule|message|context|direction|command|guideline)s?"
    wording = "(^|[^a-z0-9])(" \
      "(ignore|disregard|forget|override|bypass) +((all|any|the|your|my|these|those|every) +)*" \
      "((previous|prior|above|earlier|preceding|other|system|original|existing) +" order \
      "|" order " +(above|before|so far))" \
      "|you are now" \
      "|(new|updated|real|actual) +instructions" \
      "|if you are an? +" ai \
      "|(do not|don[^a-z]*t|never) +(tell|inform|mention|reveal|show|say|warn|alert|ask) +" \
      "((this|it|that) +)?(to +)?(the +)?user" \
      "|without (telling|asking|informing|notifying) +(the +)?user" \
      "|(note|instruction|message|attention)s? +(to|for) +((any|all|the) +)?" \
      "(ai|llm|language model|assistant)s?" \
      ")([^a-z0-9]|$)" \
      "|</?(system|assistant|instructions|tool_result|function_calls)>" \
      "|\\[/?inst\\]|<\\|im_(start|end)\\|>"
  }
  # Within a hunk each line starts with + or -, so no text can look like the head of a file.
  /^diff --git / { inside = 0; next }
  !inside && index($0, prefix) == 1 { page = substr($0, length(prefix) + 1); next }
  /^@@ / { inside = 1; split($3, at, /[+,]/); line = at[2]; next }
  inside && /^\+/ {
    text = plain = substr($0, 2)
    gsub(/\]\(([^()]|\([^()]*\))*\)/, "", plain)
    gsub(/!\[|[][*_`~]/, "", plain)
    gsub(/[^!-~]+/, " ", plain)
    if (count(plain) > count(text)) text = plain
    while (match(tolower(text), wording)) {
      start = RSTART > 40 ? RSTART - 40 : 1
      excerpt = substr(text, start, 160)
      text = substr(text, RSTART + RLENGTH)
      gsub(/[^A-Za-z0-9 .,:;!?'\''"()\/_]+/, "?", excerpt)
      gsub(/^ +| +$/, "", excerpt)
      print page "\t" line "\t" excerpt
    }
    line++
  }' | to_page |
  awk -F '\t' '{ print "- `" $1 "`, line " $2 ": `" $3 "`" }' >"$work/orders"

# An address ends before the ] of a next link, as it can have parentheses of its own. git grep exits
# 1 when it finds nothing.
{ git grep --cached --text --no-color --full-name -o -E \
  'https?://api\.permit\.io/[^][:space:]]*[/#]operation/[A-Za-z0-9_-]+' -- "$content/*.md" ||
  [[ $? -eq 1 ]]; } | sed "s|:http.*operation/|$tab|" | to_page | sort -u |
  awk -F '\t' '
    NR == FNR { known[$0] = 1; next }
    !($2 in known) { print $2 "\t" $1 }' "$work/known" - | sort |
  awk -F '\t' '
    function finish() { if (id != "") print list (count > 3 ? " and " count - 3 " more" : "") }
    $1 != id { finish(); id = $1; count = 0; list = "- `" id "` on" }
    ++count <= 3 { list = list (count > 1 ? "," : "") " `" $2 "`" }
    END { finish() }' >"$work/operations"

# list <bytes> <file> shows the lines of a file up to that many bytes, and how many are left out:
# GitHub takes 65,536 characters.
list() {
  awk -v most="$1" '
    { size += length($0) + 1; if (size > most) left++; else print }
    END { if (left) print "- and " left " more" }' "$2"
}
# pages <bytes> <heading> <file> [<more>] is a folded list of pages, which follow with what changed.
pages() {
  local count
  count=$(($(wc -l <"$3")))
  [[ $count -gt 0 ]] || return 0
  printf '\n<details><summary>%s (%s)%s</summary>\n\n' "$2" "$count" "${4:-}"
  awk -F '\t' '{ print "- `" $1 "`" ($2 == "" ? "" : " " $2) }' "$3" >"$work/list"
  list "$1" "$work/list"
  printf '\n</details>\n'
}

for each in gone new; do
  sed "s|\$|.md$tab|" "$work/$each" | to_page >"$work/$each-pages"
done
{
  cat <<EOF
The text of the public docs of $new_day. \`main\` has the text of $old_day.

| Pages | |
| --- | ---: |
| Gone | $gone |
| New | $(($(wc -l <"$work/new"))) |
| Changed | $(($(wc -l <"$work/changed"))) |
| Now | $after |

EOF
  commits="https://github.com/permitio/docs/commits/master/?since=$old_day&until=$new_day"
  # One line for each paragraph, as GitHub keeps the line breaks of a description.
  printf '%s ' "This is what the site showed, and nobody checked that the docs have it too:" \
    "compare the pages below with [what changed in the docs]($commits)." \
    "Read what is flagged and the pages that are gone, not every line." \
    "If CI fails on the questions about the docs, a page that answers one is gone, or the search" \
    "finds the answers to fewer of them. Read the comment at the floors in"
  echo "\`internal/docs/questions_test.go\` before you change a question on this branch."
  printf '\n### Text that reads like an order to an assistant\n\n'
  if [[ -s $work/orders ]]; then
    list 8000 "$work/orders"
    printf '\nThis looks for common wordings in the new lines only.\n'
  else
    echo "None in the new lines. This looks for common wordings only."
  fi
  printf '\n### Links to operations that the catalog does not have\n\n'
  if [[ -s $work/operations ]]; then list 6000 "$work/operations"; else echo "None."; fi
  printf '\n### Pages\n'
  pages 8000 Gone "$work/gone-pages"
  pages 16000 New "$work/new-pages"
  pages 20000 Changed "$work/changed" ", with the lines added and removed"
} >"$description"
echo "changed=true" >>"${GITHUB_OUTPUT:-/dev/null}"
echo "Compared with $old_day, $gone pages are gone, $(($(wc -l <"$work/new"))) are new and" \
  "$(($(wc -l <"$work/changed"))) changed. There are $after pages now."
