# Contributing

`main` holds 2.0, which is under development. Fixes for 1.x go to the
[`release/v1`](https://github.com/permitio/permit-mcp/tree/release/v1) branch, which has its own
contributing guide. Open an issue before a large change.

## Setup

You need Go 1.27 or newer (the `toolchain` line of `go.mod` picks the exact release), `jq`, `curl`
and a Unix shell. On Linux, the race detector also needs a C compiler, and the check of the image
needs Docker. Install the pinned tools into `bin/` and the Git hooks:

```sh
for tool in prek golangci-lint gitleaks trivy buildx cosign; do
  .github/scripts/fetch-tool.sh "$tool"
done
bin/prek install
```

`fetch-tool.sh` checks each download against the checksum in `tools/binaries.lock`.

## Checks

| Job in CI | Command |
| --- | --- |
| Format and lint | `bin/prek run --all-files` |
| Tests | `.github/scripts/test.sh` |
| Tests | `.github/scripts/fuzz.sh` |
| Slack scripts | see below |
| Secrets | `.github/scripts/scan-secrets.sh origin/main..HEAD` |
| Vulnerabilities | `.github/scripts/scan-vulnerabilities.sh` |
| Image (amd64), Image (arm64) | `.github/scripts/image.sh check` |

CodeQL and GitHub's dependency review of new dependencies run in CI only. The `CI` job fails unless
every other job succeeded. Start `ci.yml` by hand on `main` only: on another branch no dependency
review runs, so `CI` fails.

A merge into `main` requires:

- `CI` to pass on a branch that is up to date with `main`;
- CodeQL to find no error and no security alert of high severity or above;
- every secret scanning alert of the change to be resolved;
- one approval, and every review conversation to be resolved.

About the commands:

- zizmor runs its online audits only with `GH_TOKEN` set, as CI does.
- The tests must cover 90% of the statements of the root module. No test may skip.
- `fuzz.sh` runs each fuzz target of the root module for 10 seconds, or for `FUZZ_TIME`. An input
  that fails stays under `testdata/fuzz/`; commit it with the fix.
- The scripts exit 0 when they pass, 1 on a finding and 2 when they did not complete.
- A vulnerability without a fix is a warning. Once a release fixes it, it fails the scan.
- `image.sh check` builds the image for both platforms with an SBOM and provenance, scans both and
  signs the image, in a registry and a builder that it removes when it ends. It starts and checks
  the image of Docker's own platform; `image.sh check linux/amd64` takes the other one, under
  emulation. Its key is made for the run, and no transparency log records it.

A push to `main`, or of a `v2` tag on a commit of `main`, also signs the image with the identity of
the workflow, once `CI` passed. The public transparency log of Sigstore keeps that signature, with
the repository, the ref and the commit. The image is published nowhere yet.

The scripts that post to Slack are TypeScript. Checking them takes the Node version of `.nvmrc`:

```sh
.github/scripts/fetch-tool.sh pnpm
bin/pnpm install --frozen-lockfile
bin/pnpm run check
bin/pnpm test
```

## Changing CI

- A new job in `ci.yml` goes into the `needs` of the `ci` job, and `EXPECTED_JOBS` changes to match.
- Logic goes into a script in `.github/scripts` with a test in `tools/ci`. Print the output of other
  programs through `guard.sh`, so that it cannot run workflow commands.
- Pin an action to a commit, with its version in a comment.
- Leave GitHub's default setup of CodeQL off: with it on, GitHub rejects the results of the `codeql`
  job. A new language in the repository goes into the matrix of that job.
- Keep the names `ci.yml` and `security.yml` and their `workflow_dispatch` triggers:
  `v1-weekly.yml` starts the workflows of those names on `release/v1`.

A reviewed false positive of gitleaks goes into `.github/gitleaks-accept.txt`, with its reason. The
entry takes effect once it is merged. `main` and `release/v1` each have a list of their own, and
the scheduled scan of either reads the history of every branch, so add the entry to both lists. A
real secret is revoked, never accepted.

## API specifications

`internal/catalog/spec/` pins the specifications of the Permit API and the PDP, byte for byte as
published. `<version>` below is a directory under `api/` on the `gh-pages` branch of `permitio/PDP`;
the pinned one is `v0.10.0-rc2`, so change it here with the pin. Each download goes to a new file
first, as `curl --output` keeps the part of a transfer that broke off:

```sh
new=$(mktemp)
curl --fail --location --proto '=https' --output "$new" https://api.permit.io/v2/openapi.json &&
  cp "$new" internal/catalog/spec/permit-api.json

new=$(mktemp)
curl --fail --location --proto '=https' --output "$new" \
  'https://permitio.github.io/PDP/api/<version>/openapi.json' &&
  cp "$new" internal/catalog/spec/pdp.json
```

Then run `go generate ./internal/catalog` and commit the pin with the catalog that it writes; a test
fails when a catalog is out of date. If the generator stops at an operation that it cannot read,
naming its method and path, change the generator in `internal/catalog/gen`.

`spec-drift.yml` compares the published specifications with the pins every Tuesday, or when started
by hand. It compares what the generator makes of them, so examples and titles do not count, and of
the PDP the highest version and only the paths of the catalog. It lists the operations added,
removed or changed in one issue: it updates the open one, or else opens one. It never changes a pin
or closes the issue. Differences do not fail the run; a specification that cannot be fetched or read
does.

## Wire cases

Every operation of the two catalogs has a case in `internal/tools/testdata/wire/`, and a test fails
for one that has none. `reads_*.json` and `decisions.json` hold, per case, the arguments, the
requests that the server has to send, the answer of the stand-in and the result of the tool.
`refused.json` lists the operations that `read` refuses.

Write a case from the pinned specification, not from what the server sends or returns. The tests
check that:

- every parameter that a caller can give is in some case, never with its default value, and no two
  arguments of a case have the same value;
- every property that the specification lets an answer have is in an answer of the operation, so that
  it is either shown in a result or left out of it;
- a list that can come as an array or as a page has a case of each;
- each answer holds something with `planted` in it that the result does not.

A person has to read each new result: the tests cannot tell what must not come out.

## Updating versions

Dependabot updates the Go modules, the actions, the hooks, the npm packages and the base of the
image in `Dockerfile`. Before you merge a new base, verify the signature of its digest:

```sh
bin/cosign verify --certificate-oidc-issuer https://accounts.google.com \
  --certificate-identity keyless@distroless.iam.gserviceaccount.com \
  "gcr.io/distroless/static-debian13@sha256:<digest>"
```

By hand, to the newest release that is at least 7 days old, move:

- the Go `toolchain` line of both `go.mod` files;
- `tools/binaries.lock`, with the checksums that the release publishes. pnpm's version is in
  `package.json` too;
- the Node version, in `.nvmrc` and `package.json`, with `@types/node`;
- the images in `.github/scripts/image.sh`, by version and digest: BuildKit, the scanner that writes
  the SBOM and the registry of a run.

## Commits and pull requests

- Work on a branch and open a pull request. Pull requests are squash merged.
- Write the subject in the imperative, in at most 72 characters.
- This repository is public. [AGENTS.md](AGENTS.md) says what text in it must not contain.

There is no release process yet, as 2.0 has nothing to release.
