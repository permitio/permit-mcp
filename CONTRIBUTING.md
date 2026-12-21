# Contributing

`main` holds 2.0, which is under development. Fixes for 1.x go to the
[`release/v1`](https://github.com/permitio/permit-mcp/tree/release/v1) branch, which has its own
contributing guide. Open an issue before a large change.

## Setup

You need Go 1.27 or newer (the `toolchain` line of `go.mod` picks the exact release), `jq`, `curl`
and a Unix shell. Install the pinned tools into `bin/` and the Git hooks:

```sh
for tool in prek golangci-lint gitleaks trivy; do .github/scripts/fetch-tool.sh "$tool"; done
bin/prek install
```

`fetch-tool.sh` checks each download against the checksum in `tools/binaries.lock`.

## Checks

| Job in CI | Command |
| --- | --- |
| Format and lint | `bin/prek run --all-files` |
| Tests | `.github/scripts/test.sh` |
| Slack scripts | see below |
| Secrets | `.github/scripts/scan-secrets.sh origin/main..HEAD` |
| Vulnerabilities | `.github/scripts/scan-vulnerabilities.sh` |

New dependencies are also reviewed by GitHub's dependency review, which runs in CI only. The `CI`
job fails unless every other job succeeded; it is the one check that a merge requires.

- zizmor runs its online audits only with `GH_TOKEN` set, as CI does.
- The tests must cover 90% of the statements of the root module. No test may skip.
- The scripts exit 0 when they pass, 1 on a finding and 2 when they did not complete.

The scripts that post to Slack are TypeScript. Checking them takes the Node version of `.nvmrc`:

```sh
.github/scripts/fetch-tool.sh pnpm
cd .github/scripts
../../bin/pnpm install --frozen-lockfile
../../bin/pnpm run check
../../bin/pnpm test
```

## Changing CI

- A new job in `ci.yml` goes into the `needs` of the `ci` job, and `EXPECTED_JOBS` changes to match.
- Logic goes into a script in `.github/scripts` with a test in `tools/ci`. Print the output of other
  programs through `guard.sh`, so that it cannot run workflow commands.
- Pin an action to a commit, with its version in a comment.
- Keep the names `ci.yml` and `security.yml` and their `workflow_dispatch` triggers:
  `v1-weekly.yml` starts the workflows of those names on `release/v1`.

A reviewed false positive of gitleaks goes into `.github/gitleaks-accept.txt`, with its reason. The
entry takes effect once it is merged. A real secret is revoked, never accepted.

## Updating versions

Dependabot updates the Go modules, the actions, the hooks and the npm packages. By hand, to the
newest release that is at least 7 days old, move:

- the Go `toolchain` line of both `go.mod` files;
- `tools/binaries.lock`, with the checksums that the release publishes. pnpm's version is in
  `.github/scripts/package.json` too;
- the Node version, in `.nvmrc` and `.github/scripts/package.json`, with `@types/node`.

## Commits and pull requests

- Work on a branch and open a pull request. Pull requests are squash merged.
- Write the subject in the imperative, in at most 72 characters.
- This repository is public. [AGENTS.md](AGENTS.md) says what text in it must not contain.

There is no release process yet, as 2.0 has nothing to release.
