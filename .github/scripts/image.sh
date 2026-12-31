#!/usr/bin/env bash
# image.sh builds the image of the server for linux/amd64 and linux/arm64, with an SBOM and
# provenance, checks it and signs it. It needs Docker, Go, jq, curl and, from
# .github/scripts/fetch-tool.sh, buildx, cosign and trivy.
#
#   image.sh check [platform]      what a pull request runs: build into a registry of the run, scan
#                                  the images of both platforms, start and check the one of the
#                                  platform (by default Docker's), and sign with a key that ends
#                                  with the run
#   image.sh publish <repository>  what a push to main or of a v2 tag runs, in GitHub Actions only:
#                                  build and check as above, copy the image to the repository and
#                                  sign it there with the identity of the workflow. The image of a
#                                  version is never replaced: one that is there passes when this
#                                  workflow signed it for the same tag and commit. It does not sign
#                                  in to the registry of the repository
#   image.sh save <file>           what a private pipeline runs for an internal server: build and
#                                  check as above, and write the files of the registry of the run to
#                                  a tar file, for /var/lib/registry of another registry. It pushes
#                                  and signs nothing, as the log of the signatures is public
#   image.sh sign key|keyless <reference> <unsigned reference>
#   image.sh attested <reference>
#
# A reference is repository@sha256:digest. The registry, the builder and the network of a run are
# removed when it ends. check publishes nothing. save ends with a line that has the commit and the
# digest of the image, which is permit-mcp in the registry.
#
# Exit codes: 0 when all of it holds; 1 when a check fails; 2 when a step could not run.
set -euo pipefail

# The images that build the image of the server and hold it, by version and digest; its base is in
# Dockerfile. CONTRIBUTING.md ("Updating versions") says how to move them.
buildkit_image=moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c
sbom_image=docker/buildkit-syft-scanner:1.13.0@sha256:a190379321cf51fba8c284a1834555b55e7bf58d577d574db23370461defc430
registry_image=registry:3.1.4@sha256:5899cc96578f6bebce9d7cf8a910ced5f15b42ca5914544d2552ba8e89cfb92a

# fail writes to stderr, as what runs in $(...) can fail too.
fail() {
  echo "::error title=Image::The image step could not run: $*" >&2
  exit 2
}

finding() {
  echo "::error title=Image::$*"
  exit 1
}

usage='image.sh check [platform] | publish <repository> | save <file>
  | sign key|keyless <ref> <unsigned ref> | attested <ref>'
root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
bin=$root/bin
guard=$root/.github/scripts/guard.sh
reference='^[^@[:space:]]+@sha256:[0-9a-f]{64}$'
# Go takes no other tag for a version, so the server in the image would name another one.
release='^refs/tags/v2\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
work=$(mktemp -d "${TMPDIR:-/tmp}/image.XXXXXX")
# Set once there is something to remove.
run='' context='' pulled=()

cleanup() {
  if [[ -n $run ]]; then
    "$bin/buildx" rm "$run" >/dev/null || echo "::warning::The builder $run was not removed."
    docker rm --force --volumes "$run-registry" >/dev/null ||
      echo "::warning::The container $run-registry was not removed."
    docker network rm "$run" >/dev/null || echo "::warning::The network $run was not removed."
  fi
  [[ ${#pulled[@]} -eq 0 ]] || docker image rm "${pulled[@]}" >/dev/null ||
    echo "::warning::An image that was pulled was not removed."
  [[ -z $context ]] || rm -rf -- "$context"
  rm -rf -- "$work"
}
trap cleanup EXIT

need() {
  local tool
  for tool in "$@"; do
    [[ -x $bin/$tool ]] || fail "run .github/scripts/fetch-tool.sh $tool first"
  done
}

# platform_digest prints the digest of a platform of the index in $work/index.json.
platform_digest() {
  jq -er --arg platform "$1" '.manifests[]
    | select("\(.platform.os)/\(.platform.architecture)" == $platform) | .digest' \
    "$work/index.json" || fail "the image has no $1"
}

# attested checks that a reference is an image for linux/amd64 and linux/arm64, each with an SBOM
# and provenance, and leaves its index in $work/index.json.
attested() {
  [[ $# -eq 1 && $1 =~ $reference ]] || fail "usage: $usage"
  local ref=$1 repository=${1%@*} platforms platform manifest attestation types
  need buildx
  "$bin/buildx" imagetools inspect --raw "$ref" >"$work/index.json" || fail "could not read $ref"
  platforms=$(jq -r '[.manifests[]?.platform | select(.os != "unknown")
    | "\(.os)/\(.architecture)"] | sort | join(" ")' "$work/index.json") ||
    fail "could not read the index of $ref"
  [[ $platforms == 'linux/amd64 linux/arm64' ]] ||
    finding "The image is not for linux/amd64 and linux/arm64 alone, but for: ${platforms:-none}."
  for platform in linux/amd64 linux/arm64; do
    manifest=$(platform_digest "$platform")
    attestation=$(jq -r --arg of "$manifest" '.manifests[] | select(
      .annotations["vnd.docker.reference.type"] == "attestation-manifest"
      and .annotations["vnd.docker.reference.digest"] == $of) | .digest' "$work/index.json")
    types=''
    if [[ -n $attestation ]]; then
      "$bin/buildx" imagetools inspect --raw "$repository@$attestation" >"$work/attestation.json" ||
        fail "could not read the attestations of $platform"
      types=$(jq -r '.layers[]?.annotations["in-toto.io/predicate-type"]' "$work/attestation.json")
    fi
    grep -Fxq https://spdx.dev/Document <<<"$types" || finding "$platform has no SBOM."
    grep -Fxq https://slsa.dev/provenance/v1 <<<"$types" || finding "$platform has no provenance."
  done
  echo "$ref has an SBOM and provenance for both platforms"
}

# identity sets verify_flags to those with which cosign accepts only a signature of this run's
# workflow, ref and commit.
identity() {
  verify_flags=(--certificate-identity "https://github.com/${GITHUB_WORKFLOW_REF:?}"
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
    --certificate-github-workflow-sha "${GITHUB_SHA:?}")
}

# is_signed says whether a reference has a signature that verify_flags accept. It asks again for a
# short while, as cosign says that there is no signature also when the registry did not answer it.
# The file verified has what cosign said last.
is_signed() {
  local try
  for ((try = 1; ; try++)); do
    ! "$bin/cosign" verify "${verify_flags[@]}" "$1" >"$work/verified" 2>&1 || return 0
    [[ $try -lt 5 ]] || return 1
    sleep 5
  done
}

# published says whether the repository has a tag. It fails when it has the tag for an image that
# this workflow did not sign for the same ref and commit.
published() {
  local ref=$1:$2 there verify_flags
  if ! there=$("$bin/buildx" imagetools inspect --format '{{.Manifest.Digest}}' "$ref" \
    2>"$work/error"); then
    # What buildx says of a tag, or of a repository, that a registry does not have.
    ! grep -q ': not found$' "$work/error" || return 1
    "$guard" cat "$work/error"
    fail "$ref could not be read"
  fi
  [[ $1@$there =~ $reference ]] || fail "$ref has no digest"
  identity
  if is_signed "$1@$there"; then
    echo "$1@$there is there already as $2, signed by this workflow for this commit"
    return
  fi
  "$guard" cat "$work/verified"
  grep -Eq '^Error: (no signatures found|no matching (signatures|attestations))' \
    "$work/verified" || fail "the signature of $1@$there could not be checked"
  finding "$ref is there already and is not signed by this workflow for this commit. The image of" \
    "a version is never replaced: find out where it came from, and release the next version."
}

# sign signs a reference, and checks that the signature verifies for it and not for another digest.
sign() {
  [[ $# -eq 3 && ($1 == key || $1 == keyless) ]] || fail "usage: $usage"
  local mode=$1 ref=$2 other=$3 status=0 sign_flags verify_flags
  [[ $ref =~ $reference && $other =~ $reference ]] ||
    fail "sign and verify a digest, repository@sha256:..., never a tag"
  [[ $ref != "$other" ]] || fail "the second reference must name another digest"
  need cosign
  if [[ $mode == keyless ]]; then
    # Without the identity of a job, cosign would open a browser to sign in, and publish the email
    # address of the person in the transparency log.
    [[ ${GITHUB_ACTIONS:-} == true && -n ${ACTIONS_ID_TOKEN_REQUEST_URL:-} &&
      -n ${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-} ]] ||
      fail "keyless signing runs only in a GitHub Actions job with id-token: write"
    sign_flags=(--oidc-provider github-actions)
    identity
  else
    (cd "$work" && COSIGN_PASSWORD='' "$bin/cosign" generate-key-pair \
      --output-key-prefix throwaway) || fail "generating a key pair failed"
    # A signing config that names no transparency log and no timestamp service: nothing is
    # published.
    "$bin/cosign" signing-config create --out "$work/offline.json" ||
      fail "writing the signing config failed"
    sign_flags=(--key "$work/throwaway.key" --signing-config "$work/offline.json")
    verify_flags=(--key "$work/throwaway.pub" --insecure-ignore-tlog=true)
  fi
  COSIGN_PASSWORD='' "$guard" "$bin/cosign" sign --yes "${sign_flags[@]}" "$ref" ||
    fail "signing $ref failed"
  if ! is_signed "$ref"; then
    "$guard" cat "$work/verified"
    finding "The signature of $ref does not verify."
  fi
  "$bin/cosign" verify "${verify_flags[@]}" "$other" >"$work/other" 2>&1 || status=$?
  [[ $status -ne 0 ]] || finding "The signature also verifies for another digest, $other."
  if ! grep -q 'no signatures found' "$work/other"; then
    "$guard" cat "$work/other"
    fail "$other could not be checked"
  fi
  echo "The signature of $ref is verified, and $other has none"
}

# start runs a registry on this machine and a builder that pushes to it, on a network of their own.
start() {
  need buildx
  # buildx keeps its builders in the Docker configuration of the user unless it is told otherwise.
  export BUILDX_CONFIG=$work/buildx
  local name=permit-mcp-image-$$-$RANDOM address
  docker network create "$name" >/dev/null || fail "creating a network failed"
  run=$name
  docker run -d --name "$run-registry" --network "$run" --network-alias registry \
    --publish 127.0.0.1:0:5000 "$registry_image" >/dev/null || fail "starting the registry failed"
  address=$(docker port "$run-registry" 5000/tcp) || fail "the registry has no published port"
  registry=${address%%$'\n'*}
  curl --silent --fail --output /dev/null --retry 20 --retry-delay 1 --retry-all-errors \
    "http://$registry/v2/" || fail "the registry does not answer"
  # By default the builder writes the whole event of a GitHub Actions run into the provenance, with
  # the name and the email address of whoever pushed.
  "$bin/buildx" create --name "$run" --driver docker-container \
    --driver-opt "image=$buildkit_image,network=$run,provenance-add-gha=false" >/dev/null ||
    fail "creating a builder failed"
}

# build compiles the server for both platforms and pushes the image to the registry of the run. It
# sets image, digest and commit.
build() {
  local toolchain arch builder='' output
  commit=$(git -C "$root" rev-parse HEAD) || fail "this is not a checkout"
  # The time of the commit, so that the same commit gives the same image of each platform.
  SOURCE_DATE_EPOCH=$(git -C "$root" log -1 --format=%ct)
  export SOURCE_DATE_EPOCH
  toolchain=$(go -C "$root" mod edit -json | jq -er .Toolchain) || fail "go.mod names no toolchain"
  # The context of the build holds the two binaries and nothing else. It is under bin/, which git
  # ignores, so that the provenance names the commit and the repository.
  mkdir -p "$bin"
  context=$(mktemp -d "$bin/context.XXXXXX")
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch GOAMD64=v1 GOARM64=v8.0 GOTOOLCHAIN=$toolchain \
      GOWORK=off GOFLAGS=-mod=readonly "$guard" go -C "$root" build -trimpath -buildvcs=true \
      -ldflags=-s -o "$context/linux/$arch/permit-mcp" ./cmd/permit-mcp ||
      fail "building for $arch failed"
  done
  if [[ ${GITHUB_ACTIONS:-} == true ]]; then
    builder=,builder-id=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID
    builder+=/attempts/$GITHUB_RUN_ATTEMPT
  fi
  # rewrite-timestamp sets the times of the files in the image to that of the commit.
  output=type=image,name=registry:5000/permit-mcp,push=true,registry.insecure=true
  output+=,rewrite-timestamp=true
  "$guard" "$bin/buildx" build --builder "$run" --platform linux/amd64,linux/arm64 \
    --file "$root/Dockerfile" --provenance "mode=max$builder" --sbom "generator=$sbom_image" \
    --label "org.opencontainers.image.revision=$commit" --metadata-file "$work/metadata.json" \
    --output "$output" \
    "$context" || fail "the build failed"
  digest=$(jq -er '."containerimage.digest"' "$work/metadata.json") ||
    fail "the build gave no digest"
  image=$registry/permit-mcp@$digest
}

# verify checks the SBOM and provenance of the built image, scans the images of both platforms and
# runs the one of <platform>, whose version has to be <release> when there is one. It pulls each by
# digest.
verify() {
  local platform=$1 release_tag=${2:-} each one
  attested "$image"
  for each in linux/amd64 linux/arm64; do
    one=$registry/permit-mcp@$(platform_digest "$each")
    docker pull --quiet "$one" >/dev/null || fail "pulling $one failed"
    pulled+=("$one")
    if [[ $each == "$platform" ]]; then
      "$root/.github/scripts/check-image.sh" "$one" "$commit" ${release_tag:+"$release_tag"}
    fi
    docker save --output "$work/image.tar" "$one" || fail "saving the image failed"
    "$root/.github/scripts/scan-vulnerabilities.sh" --image "$work/image.tar"
  done
}

# copy gives an image of the registry of the run, or of its repository, a tag. It keeps the digest.
copy() {
  "$guard" "$bin/buildx" imagetools create --tag "$1" "$2" || fail "tagging $1 failed"
}

# docker_platform prints the platform that Docker runs by default.
docker_platform() {
  docker version --format '{{.Server.Os}}/{{.Server.Arch}}' || fail "Docker does not answer"
}

check() {
  [[ $# -le 1 ]] || fail "usage: $usage"
  local platform=${1:-}
  [[ -n $platform ]] || platform=$(docker_platform)
  [[ $platform == linux/amd64 || $platform == linux/arm64 ]] ||
    fail "there is no image for $platform"
  need buildx cosign trivy
  start
  build
  verify "$platform"
  # The image of the platform is part of the index, and only the index is signed.
  sign key "$image" "$registry/permit-mcp@$(platform_digest "$platform")"
}

publish() {
  [[ $# -eq 1 ]] || fail "usage: $usage"
  [[ ${GITHUB_ACTIONS:-} == true && ${GITHUB_EVENT_NAME:-} == push &&
    (${GITHUB_REF:-} == refs/heads/main || ${GITHUB_REF:-} =~ $release) ]] ||
    fail "publish runs only in GitHub Actions, for a push to main or of a tag such as v2.0.1"
  local repository=$1 tag platform release_tag=''
  [[ $GITHUB_REF != refs/tags/* ]] || release_tag=${GITHUB_REF#refs/tags/}
  [[ $repository =~ ^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$ ]] ||
    fail "the repository must be a registry and a path, without a tag or a digest"
  need buildx cosign trivy
  if [[ -n $release_tag ]]; then
    ! published "$repository" "$release_tag" || return 0
  fi
  platform=$(docker_platform)
  start
  build
  verify "$platform" "$release_tag"
  tag=${release_tag:-sha-$commit}
  # Under a tag of this attempt until it is signed, so that the tag of the commit or of the release
  # never names an unsigned image.
  copy "$repository:sha-$commit-${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:?}" "$image"
  sign keyless "$repository@$digest" "$repository@$(platform_digest "$platform")"
  copy "$repository:$tag" "$repository@$digest"
  echo "Published and signed $repository@$digest, tagged $tag" \
    >>"${GITHUB_STEP_SUMMARY:-/dev/null}"
}

save() {
  [[ $# -eq 1 && -n $1 ]] || fail "usage: $usage"
  need buildx trivy
  local platform
  platform=$(docker_platform)
  start
  build
  # As in CI, a changed checkout is refused, as the line below names its commit.
  CI=true verify "$platform"
  docker cp "$run-registry:/var/lib/registry" - >"$1" || fail "the image could not be saved"
  echo "$1 has sha-$commit@$digest"
}

command=${1:-}
[[ $# -eq 0 ]] || shift
case $command in
check) check "$@" ;;
publish) publish "$@" ;;
save) save "$@" ;;
sign) sign "$@" ;;
attested) attested "$@" ;;
*) fail "usage: $usage" ;;
esac
