#!/usr/bin/env bash
# check-image.sh <image> <commit> [release] checks an image of the server in the local Docker:
#   - it runs as a numeric user that is not root, `permit-mcp http` by default, and sets no setting
#     but PERMIT_MCP_LISTEN=:8080;
#   - `version` names <commit>, and is <release> when there is one;
#   - the server is its only program, so it holds no shell;
#   - with a read-only filesystem and no capabilities, the server answers /livez and /readyz with
#     200 and /mcp without a token with 401, and SIGTERM ends it with exit code 0.
# The settings of the server are fake, on names that are reserved for tests, so nothing is reached.
#
# Exit codes: 0 when all of that holds; 1 when a check fails; 2 when a check could not run.
set -euo pipefail

fail() {
  echo "::error title=Image check::The image check could not run: $*"
  exit 2
}

finding() {
  echo "::error title=Image check::$*"
  exit 1
}

[[ ($# -eq 2 || $# -eq 3) && -n $1 && $2 =~ ^[0-9a-f]{40}$ ]] ||
  fail "usage: check-image.sh <image> <commit> [release]"
image=$1
commit=$2
release=${3:-}
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
guard=$root/.github/scripts/guard.sh
work=$(mktemp -d "${TMPDIR:-/tmp}/check-image.XXXXXX")
containers=()
cleanup() {
  # A container that stays does not change the result of the check.
  [[ ${#containers[@]} -eq 0 ]] || docker rm --force --volumes "${containers[@]}" >/dev/null ||
    echo "::warning::A container of the image check was not removed."
  chmod -R u+w "$work"
  rm -rf -- "$work"
}
trap cleanup EXIT
locked=(--read-only --cap-drop=ALL --security-opt=no-new-privileges)

# The configuration of the image.
docker image inspect --format '{{json .Config}}' "$image" >"$work/config.json" ||
  fail "Docker has no image $image"
jq -e 'type == "object"' "$work/config.json" >/dev/null || fail "Docker has no image $image"
user=$(jq -r '.User // ""' "$work/config.json")
# Kubernetes can tell that a user is not root only from a number.
[[ $user =~ ^[1-9][0-9]*(:[1-9][0-9]*)?$ ]] ||
  finding "The image runs as the user \"$user\", not as a numeric user other than root."
jq -e '.Entrypoint == ["/usr/local/bin/permit-mcp"] and .Cmd == ["http"]' \
  "$work/config.json" >/dev/null ||
  finding "The entrypoint and command of the image are not permit-mcp http."
extra=$(jq -r '[.Env[]? | split("=")[0]
  | select(IN("PATH", "SSL_CERT_FILE", "PERMIT_MCP_LISTEN") | not)] | join(", ")' \
  "$work/config.json")
[[ -z $extra ]] || finding "The image sets $extra, and may set PERMIT_MCP_LISTEN only."
jq -e '.Env // [] | index("PERMIT_MCP_LISTEN=:8080")' "$work/config.json" >/dev/null ||
  finding "The image does not set PERMIT_MCP_LISTEN=:8080, so nothing outside it reaches it."

# The version, which the go command stamped from the checkout.
printed=$(docker run --rm --network none "${locked[@]}" "$image" version) ||
  finding "docker run <image> version failed."
version=${printed#permit-mcp }
stamped=${version%+dirty}
# A version of a commit ends in its short hash; a release is a tag of the commit.
if [[ $stamped != *-${commit:0:12} ]] &&
  ! { [[ $stamped =~ ^v2\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] &&
    grep -Fxq -- "$stamped" < <(git -C "$root" tag --points-at "$commit"); }; then
  "$guard" printf '%s\n' "$printed"
  finding "The version of the image does not name the commit ${commit:0:12}."
fi
if [[ -n $release && $stamped != "$release" ]]; then
  "$guard" printf '%s\n' "$printed"
  finding "The version of the image is not the release $release."
fi
[[ $version == "$stamped" || ${CI:-} != true ]] ||
  finding "The image was built from a changed checkout: its version ends in +dirty."

# The filesystem. A program that could be run is an executable ELF file; a script needs one too.
container=$(docker create "$image") || fail "creating a container failed"
containers+=("$container")
docker export "$container" -o "$work/filesystem.tar" || fail "exporting the filesystem failed"
mkdir "$work/filesystem"
tar -xf "$work/filesystem.tar" -C "$work/filesystem" || fail "unpacking the filesystem failed"
# A program that can be run and not read would not be looked at.
chmod -R u+rwX "$work/filesystem" || fail "reading the filesystem failed"
: >"$work/programs"
while IFS= read -r -d '' file; do
  if [[ $(head -c 4 "$file" | od -An -tx1 | tr -d ' \n') == 7f454c46 ]]; then
    printf '%s\n' "${file#"$work/filesystem/"}" >>"$work/programs"
  fi
done < <(find "$work/filesystem" -type f -perm -u+x -size +0 -print0)
if [[ $(cat "$work/programs") != usr/local/bin/permit-mcp ]]; then
  "$guard" cat "$work/programs"
  finding "The programs of the image are not the server alone, so it may hold a shell."
fi

# The server, with fake settings on names that are reserved for tests.
server=$(docker create "${locked[@]}" --publish 127.0.0.1:0:8080 \
  --env PERMIT_API_URL=https://api.example.test \
  --env PERMIT_PDP_URL=https://pdp.example.test \
  --env PERMIT_API_AUDIENCE=https://api.example.test \
  --env PERMIT_MCP_URL=https://mcp.example.test/mcp \
  --env PERMIT_MCP_ISSUER=https://idp.example.test \
  --env PERMIT_MCP_JWKS_URL=https://idp.example.test/jwks \
  --env PERMIT_MCP_ALGORITHMS=RS256 \
  --env PERMIT_MCP_TOKEN_URL=https://idp.example.test/token \
  --env PERMIT_MCP_CLIENT_ID=permit-mcp \
  --env PERMIT_MCP_CLIENT_SECRET=FAKE \
  "$image") || fail "creating the server failed"
# Before it starts, so that one that does not start is removed too.
containers+=("$server")
docker start "$server" >/dev/null || fail "starting the server failed"

logs() {
  "$guard" docker logs "$server" || echo "::warning::The log of the server could not be read."
}

# A server that has already exited has no published port.
address=$(docker port "$server" 8080/tcp) || address=''
address=${address%%$'\n'*}

# status prints the HTTP status of a request to the server, and 000 when there is none.
status() {
  curl --silent --output /dev/null --max-time 5 --write-out '%{http_code}' "$@" || true
}

live=000
for ((i = 0; i < 60; i++)); do
  [[ -z $address ]] || live=$(status "http://$address/livez")
  [[ $live != 200 ]] || break
  [[ $(docker inspect --format '{{.State.Running}}' "$server") == true ]] || break
  sleep 0.5
done
if [[ $live != 200 ]]; then
  logs
  finding "The server did not start: /livez did not answer 200."
fi
ready=$(status "http://$address/readyz")
[[ $ready == 200 ]] || finding "/readyz answered $ready, not 200."
answer=$(status --request POST --header 'Host: mcp.example.test' \
  --header 'Content-Type: application/json' \
  --header 'Accept: application/json, text/event-stream' \
  --data '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' "http://$address/mcp")
[[ $answer == 401 ]] || finding "A request without a token to /mcp answered $answer, not 401."

# docker stop sends SIGTERM, and SIGKILL after the timeout.
docker stop -t 60 "$server" >/dev/null || fail "stopping the server failed"
code=$(docker inspect --format '{{.State.ExitCode}}' "$server")
if [[ $code != 0 ]]; then
  logs
  finding "SIGTERM did not end the server cleanly: exit code $code."
fi
echo "Image check: the image passed every check, as permit-mcp $version"
