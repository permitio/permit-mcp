#!/usr/bin/env bash
# docs-download.sh FOLDER downloads the public docs of Permit into FOLDER, which must be new or
# empty, for tools/cmd/docstext to convert. It leaves there:
#
#   date                the day of the download, in UTC, such as 2026-12-29
#   paths               the paths of all pages, one on a line, sorted, such as /how-to/SDLC/CI-CD/
#   pages/<path>.html   each page as it was published, and pages/index.html for the path /
#
# The paths are those of the sitemap. The site redirects a path with a capital to the same one
# without, and to nothing else.
#
# Needs curl. DOCS_URL replaces the address of the docs, and MIN_PAGES the least number of pages.
#
# Exit codes: 0 when every page is there; 2 when it did not complete. FOLDER then stays empty, but
# for the case that the last step failed, which moves the files there.
set -Eeuo pipefail
# The order of the paths is that of their bytes, and A-Z has the letters of ASCII alone.
export LC_ALL=C

fail() {
  echo "::error title=Docs download::The download did not complete: $*"
  exit 2
}
trap 'fail "line $LINENO failed"' ERR

[[ $# -eq 1 ]] || fail "usage: docs-download.sh FOLDER"
url=${DOCS_URL:-https://docs.permit.io}
least=${MIN_PAGES:-600}
guard=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/guard.sh
mkdir -p -- "$1"
folder=$(CDPATH='' cd -- "$1" && pwd)
content=$(ls -A -- "$folder")
[[ -z $content ]] || fail "$1 is not empty"
work=$(mktemp -d "${TMPDIR:-/tmp}/docs-download.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
cd -- "$work"

# download <list> saves what the file <list> has, which is sorted and has an address and the name of
# a file on each line. It tries what failed again, three times in all.
download() {
  local wait
  for wait in 0 10 30; do
    sleep "$wait"
    awk '{ printf "url = \"%s\"\noutput = \"%s\"\n", $1, $2 }' "$1" >config
    # curl has one exit code for all transfers, so the line that it writes for each one counts.
    curl --disable --silent --show-error --location --proto "=${url%%:*}" \
      --parallel --parallel-max 4 --connect-timeout 20 --max-time 60 --max-filesize 20000000 \
      --create-dirs --config config \
      --write-out '%{exitcode} %{http_code} %{url_effective} %{url} %{filename_effective}\n' \
      >results 2>errors || true
    awk '$1 == 0 && $2 == 200 && tolower($3) == tolower($4) { print $4, $5 }' results |
      sort | comm -23 "$1" - >missing
    mv missing "$1"
    [[ -s $1 ]] || return 0
  done
  "$guard" cat errors results
  fail "these are missing: $(awk '{ printf "%s ", $1 }' "$1")"
}

echo "$url/sitemap.xml sitemap.xml" >list
download list
[[ $(<sitemap.xml) == *'</urlset>' ]] || fail "the sitemap is cut off"
tr '<' '\n' <sitemap.xml | sed -n 's/^loc>//p' | sort -u >addresses
count=$(($(wc -l <addresses)))
# [ takes a least number that is none for an error, and [[ would evaluate it.
[ "$count" -ge "$least" ] || fail "the sitemap has $count pages, and not at least $least"

# A path becomes the name of a file and a line for curl, so this is what keeps a page in the folder.
path_re='^/([A-Za-z0-9][A-Za-z0-9._-]*/)*$'
while IFS= read -r address; do
  path=${address#"$url"}
  if [[ $address != "$url"/* || ! $path =~ $path_re ]]; then
    "$guard" echo "$address"
    fail "the sitemap has an address that is no page of $url; the log above shows it"
  fi
  echo "$path" >>paths
  name=${path#/}
  name=${name%/}
  echo "$address pages/${name:-index}.html" >>list
done <addresses
download list
date -u +%F >./date
mv -- date paths pages "$folder"
echo "Downloaded $count pages of $url"
