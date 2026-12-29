#!/usr/bin/env bash
#
# Scans the whole history of the checkout in the working directory with
# gitleaks, reading no configuration from it. The gitleaks job of ci.yml runs
# it.
#
# Usage: gitleaks-scan.sh GITLEAKS
#
# GITLEAKS is the gitleaks binary; EVENT is the event's name; RUNNER_TEMP holds
# the scan's files. A pull request controls the checkout, so gitleaks reads
# nothing from it: not its .gitleaks.toml (the default rules come from a config
# written here), not its gitleaks:allow comments, and not its .gitleaksignore.
# gitleaks reads a .gitleaksignore from the directory it scans whatever
# --gitleaks-ignore-path says, so it scans a bare mirror of the history, which
# has no working tree, with the ignore path an empty directory.
#
# The one exception is .github/gitleaks-accept.txt: exact fingerprints
# (commit:file:rule:line) of reviewed false positives, each with a reason. A
# fingerprint names one commit, so an entry can never hide a secret committed
# later, and every entry is printed as a notice. On a pull request the list is
# read from the base, HEAD^1 (the merge commit's first parent), so a pull
# request cannot accept a secret it commits itself. If the base predates that
# file, only its reviewed .github/gitleaks-history.ignore entries count.
# On other events the list is read from HEAD.
#
# gitleaks's own commit count depends on the git log format and can read 0, so
# the proof that it ran is the mirror's commit count and the bytes gitleaks
# reports. Exits 1 on a finding, and 2 when the checkout is shallow, the history
# is empty, a pull request's HEAD has no parent, nothing was scanned, or the
# accept list has a line that is not a fingerprint and a reason.
set -euo pipefail

# Exits 2, as a check that did not run, when a variable it reads is unset.
require() {
  local name
  for name in "$@"; do
    if [[ -z ${!name+set} ]]; then
      echo "::error title=${0##*/}::did not run: ${name} unset"
      exit 2
    fi
  done
}

require RUNNER_TEMP EVENT
gitleaks=${1:?usage: gitleaks-scan.sh GITLEAKS}
accept=.github/gitleaks-accept.txt
historical=.github/gitleaks-history.ignore
accept_line='^([0-9a-f]{40}:[^:[:space:]]+:[a-z0-9-]+:[0-9]+)[[:space:]]+#[[:space:]]*[^[:space:]]'

if [[ $(git rev-parse --is-shallow-repository) != false ]]; then
  echo "::error title=gitleaks::The checkout is shallow, so the history is incomplete."
  exit 2
fi
history="$RUNNER_TEMP/history.git"
git clone --quiet --mirror . "$history"
commits=$(git -C "$history" rev-list --all --count)
if [[ ${commits:-0} -eq 0 ]]; then
  echo "::error title=gitleaks::The history holds no commit to scan."
  exit 2
fi
config="$RUNNER_TEMP/gitleaks.toml"
cat >"$config" <<'TOML'
[extend]
useDefault = true

[[rules]]
id = "permit-api-key"
description = "Permit API key"
regex = '''permit_key_[A-Za-z0-9]{20,}'''
keywords = ["permit_key_"]

# internal/docs/content/ on the branches of 2.0 is for a copy of the public docs (PER-22282), with
# sample headers, logins and keys. One match of the default rules for these can reach over several
# of them, so accepting a sample would hide a real secret next to it. The folder has rules of its
# own instead, which match each header, login and key by itself.
#
# They accept only the sample values, as the .gitleaks.toml of permitio/docs does, and any other
# value is reported. The scans read the history of every branch, so main has the same rules, and a
# value stays when the docs drop it.
[[allowlists]]
description = "Text of the public docs, where the docs- rules find these"
targetRules = ["curl-auth-header", "curl-auth-user", "private-key"]
paths = ['''^internal/docs/content/''']

[[allowlists]]
description = "An Erlang function in the text of the public docs"
targetRules = ["generic-api-key"]
condition = "AND"
paths = ['''^internal/docs/content/''']
regexes = ['''^evaluations/2$''']

[[rules]]
id = "docs-curl-auth-header"
description = "Token in a header in the text of the public docs"
path = '''^internal/docs/content/'''
regex = '''\B(?:-H|--header)(?:=|[ \t]{0,5})["'](?i:Authorization:[ \t]{0,5}(?:(?:Basic|Bearer|(?:Api-)?Token)[ \t])?|(?:X-(?:[a-z]+-)?)?(?:Api-?)?(?:Key|Token):[ \t]{0,5})([\w=~@.+/-]{8,})["']'''
entropy = 2.75
[[rules.allowlists]]
regexes = [
  '''^API_SECRET_KEY$''',
  '''^YOUR_[A-Z_]+$''',
  '''^permit_env_api_key$''',
  # The logins of sample web apps, which run on the reader's machine.
  '''^(johns|janes)-session$''',
  '''^session-of-(john|jane)$''',
  '''^demo-(john|jane)$''',
  '''^john-token$''',
]

[[rules]]
id = "docs-curl-auth-user"
description = "Login in the text of the public docs"
path = '''^internal/docs/content/'''
regex = '''\B(?:-u|--user)(?:=|[ \t]{0,5})("[^":]*:[^"]*"|'[^':]*:[^']*'|(?:"[^"]+"|'[^']+'|[\w$@.-]+):(?:"[^"]+"|'[^']+'|[^\s'"\x60/][^\s'"\x60]*))'''
entropy = 2
[[rules.allowlists]]
regexes = [
  '''^'(john|jane)@permit\.io:only-for-this-test'$''',
  '''^"(john|jane)@permit\.io:\$DEMO_PASSWORD"$''',
  '''^username:password$''',
]

# This finds a key however short, and one without its END line too.
[[rules]]
id = "docs-private-key"
description = "Private key in the text of the public docs"
path = '''^internal/docs/content/'''
regex = '''(?i)-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY(?: BLOCK)?-----(?:[\s\S]*?KEY(?: BLOCK)?-----|[\s\S]{0,200}?[a-z0-9+/=]{40,})'''
keywords = ["-----begin"]
[[rules.allowlists]]
regexes = [
  '''^-----BEGIN [A-Z ]+-----\s+\[Your [A-Za-z ]+\]\s+-----END [A-Z ]+-----$''',
  # The start that every OpenSSH key has, cut short with "...".
  '''^-----BEGIN [A-Z ]+-----\s+b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAA\.\.\.\s+-----END [A-Z ]+-----$''',
]
TOML
ignores="$RUNNER_TEMP/gitleaks-ignores"
mkdir -p "$ignores"
: >"$ignores/.gitleaksignore"

source=HEAD
if [[ $EVENT == pull_request ]]; then
  if ! git rev-parse --verify --quiet 'HEAD^1^{commit}' >/dev/null; then
    echo "::error title=gitleaks::HEAD has no parent, so there is no base to read ${accept} from."
    exit 2
  fi
  source=HEAD^1
fi
if [[ -n $(git ls-tree --name-only "$source" -- "$accept") ]]; then
  echo "Reading ${accept} from ${source}."
  git show "${source}:${accept}" >"$RUNNER_TEMP/gitleaks-accept.txt"
  # The squash of #2 gave two already reviewed fixtures new fingerprints. Its own
  # tree cannot contain its commit ID. Only the first PR based on that exact commit
  # needs these entries here. Later bases include them in the reviewed list.
  squash=57eac5ddab41e847913cb15a61a09e1621259888
  if [[ $EVENT == pull_request && $(git rev-parse "$source") == "$squash" ]]; then
    {
      echo "$squash:tests/test_migration_skill.py:generic-api-key:512  # fixture request UUID"
      echo "$squash:tests/support.py:permit-api-key:29  # synthetic redaction fixture"
    } >>"$RUNNER_TEMP/gitleaks-accept.txt"
  fi
  line_no=0
  while IFS= read -r line || [[ -n $line ]]; do
    line_no=$((line_no + 1))
    [[ $line =~ ^[[:space:]]*(#|$) ]] && continue
    if [[ ! $line =~ $accept_line ]]; then
      echo "::error title=gitleaks::${source}:${accept}:${line_no} is not a fingerprint and a" \
        "reason."
      exit 2
    fi
    echo "${BASH_REMATCH[1]}" >>"$ignores/.gitleaksignore"
    echo "::notice title=gitleaks::Accepted as a false positive: ${line}"
  done <"$RUNNER_TEMP/gitleaks-accept.txt"
elif [[ $EVENT == pull_request && -n $(git ls-tree --name-only HEAD^1 -- "$historical") ]]; then
  git show "HEAD^1:$historical" >"$RUNNER_TEMP/historical"
  while IFS= read -r entry || [[ -n $entry ]]; do
    [[ $entry =~ ^# ]] && continue
    [[ $entry =~ ^[0-9a-f]{40}:[^:]+:[a-z0-9-]+:[0-9]+$ ]] || exit 2
    echo "$entry" >>"$ignores/.gitleaksignore"
    echo "::notice title=gitleaks::Accepted as a false positive: $entry"
  done <"$RUNNER_TEMP/historical"
fi

status=0
"$gitleaks" git --config "$config" --gitleaks-ignore-path "$ignores" --ignore-gitleaks-allow \
  --log-opts='--pretty=medium --all' --redact --no-banner --no-color --verbose \
  --exit-code 1 "$history" 2>&1 |
  tee "$RUNNER_TEMP/gitleaks.txt" || status=$?
bytes=$(sed -nE 's/.* scanned ~([0-9]+) bytes.*/\1/p' "$RUNNER_TEMP/gitleaks.txt" | tail -n 1)
if [[ ${bytes:-0} -eq 0 ]]; then
  echo "::error title=gitleaks::gitleaks scanned nothing in ${commits} commits."
  exit 2
fi
if [[ $status -ne 0 ]]; then
  echo "::error title=gitleaks::Secrets found in the history; see the log. Rotate each one;" \
    "removing it from the files does not remove it from history."
  exit 1
fi
echo "gitleaks scanned ${bytes} bytes of ${commits} commits and found no secret."
