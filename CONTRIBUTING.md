# Contributing

`main` holds 2.0, which is under development. Fixes for 1.x go to the
[`release/v1`](https://github.com/permitio/permit-mcp/tree/release/v1) branch, which has its own
contributing guide. Open an issue before a large change.

## Setup

You need Go 1.27 or newer, `jq`, `curl` and a Unix shell. A Go that is older than the release in the
`toolchain` line of `go.mod` fetches that release, and a newer one is used as it is. On Linux, the
race detector also needs a C compiler, and the check of the image needs Docker. Install the pinned
tools into `bin/` and the Git hooks:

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
| Tests | `.github/scripts/surface-changes.sh origin/main` |
| Conformance | `.github/scripts/conformance.sh` |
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
- No test may depend on the speed of the machine. On the real clock it waits for events, never for a
  fixed time. One that holds up an answer runs in a `synctest` bubble, or a limit of the code could
  run out before the next step of the test.
- `fuzz.sh` runs each fuzz target of the root module for 10 seconds, or for `FUZZ_TIME`. An input
  that fails stays under `testdata/fuzz/`; commit it with the fix.
- The scripts exit 0 when they pass, 1 on a finding and 2 when they did not complete.
- A vulnerability without a fix is a warning. Once a release fixes it, it fails the scan.
- `image.sh check` builds the image for both platforms with an SBOM and provenance, scans both and
  signs the image, in a registry and a builder that it removes when it ends. It starts and checks
  the image of Docker's own platform, or of the one that you name, such as `linux/amd64`, which can
  need emulation. Its key is made for the run, and no transparency log records it.

A push to `main`, or of a tag such as `v2.0.1` on a commit of `main`, also signs the image with the
identity of the workflow, once `CI` passed. The public transparency log of Sigstore keeps that
signature, with the repository, the ref and the commit. The image is published nowhere yet.

### What clients see

`internal/server/testdata/surface.json` holds the server's instructions and, for each tool, its scope
and what `tools/list` says of it to a caller who granted every scope. One who granted fewer sees only
the tools of those scopes. A test fails when the file is out of date. Update it, check the diff and
commit it with the change:

```sh
go test ./internal/server -run '^TestSurfaceSnapshot$' -update
```

On a pull request, CI compares it with the one of the base branch and writes each change to the log
and the job summary, as BREAKING or non-breaking. A label fails nothing. `surface-changes.sh` prints
the same for any base, compared with the last commit that the branch shares with it.

### MCP conformance

`conformance.sh` runs the [MCP conformance suite](https://github.com/modelcontextprotocol/conformance)
against the built `permit-mcp http`, for each version of the protocol that the server serves. It
takes the Node version of `tools/conformance/.nvmrc` and pnpm:

```sh
.github/scripts/fetch-tool.sh pnpm
.github/scripts/conformance.sh
```

`tools/cmd/conformancepeers` stands in for the identity provider and the Permit API, all on
loopback, and adds a token to each request of the suite, which cannot send one. The suite checks no
authorization of a server; the tests of `internal/oauth` and `internal/server` do.

`tools/conformance/expected-failures.yml` lists the checks that may fail, with the reason: most need
the tools, prompts and resources of the suite's example server. Another failure fails the run, and so
does a listed check that passes. The suite scores only some of its scenarios for a version of the
protocol and only reports on the others; `conformance.sh` also runs `http-header-validation` on its
own, which it does not score. Do not list a failure that shows a defect of the server.

## Slack messages

The workflows post to Slack with the action `permitio/actions/slack-notify`. `message` in a step
says which kind of message it is, and `config` holds its titles and texts, and which counts it
shows. [The action's README](https://github.com/permitio/actions/blob/main/slack-notify/README.md)
describes both.

To change a text, change `config` in the workflow. The counts come from the outputs of the jobs.

To try a message without posting it, work on a branch: add `dry-run: true` to the inputs of the
step, let the `if` of its job pass there, and start the workflow by hand. The output `payload` of
the step is the message as JSON. Never print that of a security message, as the logs are public. A
test fails while `dry-run` is there.

The last step of each of these jobs posts with curl when the action did not start. When GitHub
cannot download the action, no step runs, and only the failed run shows it. Nothing escapes the text
of the last step, so put no branch name or other text from outside in it.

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

A test also fails for a new operation of the Permit API until someone has decided about it. Its
entry goes into `internal/catalog/entries_<section>.go`, by the part of the path after `/v2/`. When
in doubt, leave it closed: without `Exposed`, and with the `Reason`. The tier goes by the worst that
the operation can do, not by the HTTP method: `read` changes nothing, `data_write` changes users,
tenants, role assignments and other data, `policy_write` changes what the policy allows, `delete`
removes something, also as a side effect, and `admin` is for the organization, its projects,
environments, members and keys. `Fields` lists what a caller needs of the answer, and never a
secret. No tool shows the answer to a write yet, only what a read has afterwards. A second person
reviews each entry. The operation needs a wire case too, as below.

`spec-drift.yml` compares the published specifications with the pins every Tuesday, or when started
by hand. It compares what the generator makes of them, so what that leaves out does not count, such
as examples, titles and the descriptions of operations, and of the PDP the highest version and only
the paths of the catalog. It lists the operations added, removed or changed in one issue: it updates
the open one, with a comment when the list has changed, or else opens one. It never changes a pin or
closes the issue. Differences do not fail the run; a specification that cannot be fetched or read
does, and the run then posts to Slack.

## Wire cases

Every operation of the two catalogs has a case in `internal/tools/testdata/wire/`, and a test fails
for one that has none. `reads_*.json` and `decisions.json` hold, per case, the arguments, the
requests that the server has to send, the answer of the stand-in and the result of the tool.
`plans_*.json` has the same for each write that can be planned, with an answer for each request, and
without the plan id, its expiry, the effects and the note on the confirmation in the result, which
the test checks itself. Every request of a plan is a read. `applies_*.json` has, for the same
writes, what the apply of that plan sends after it read the state again: the write and what is read
back, each with its answer, and the result. Its arguments and first answers are those of the plan
with the same operation and name. `refused.json` lists the operations that no tool runs.

A case leaves out what the tests expect of each one: the three requests that open the session and,
in the result of a read, a plan or an apply, `operation` and `organization_id`. A list that `read`
gets without `per_page` is asked for with 30, so that goes into the `query` of its request. An
`organization_id` in an answer is `aaaaaaaa-0000-4000-8000-00000000000a`, the organization of the
session, as the server refuses the answer of another one.

Write a case from the pinned specification, not from what the server sends or returns. The tests
check that:

- every parameter that a caller can give is in some case. A case of a read gives none its default
  value, and no two the same value, unless they are booleans;
- every property that the specification lets an answer have is in an answer of the operation, so that
  it is either shown in a result or left out of it;
- a list that can come as an array or as a page has a case of each;
- each answer holds something with `planted` in it that the result does not.

A person has to read each new result: the tests cannot tell what must not come out.

## Updating versions

Dependabot updates the Go modules, the actions, the hooks, the MCP conformance suite and the base of
the image in `Dockerfile`. Before you merge a new base, verify the signature of its digest:

```sh
bin/cosign verify --certificate-oidc-issuer https://accounts.google.com \
  --certificate-identity keyless@distroless.iam.gserviceaccount.com \
  "gcr.io/distroless/static-debian13@sha256:<digest>"
```

By hand, to the newest release that is at least 7 days old, move:

- the Go `toolchain` line of both `go.mod` files;
- `tools/binaries.lock`, with the checksums that the release publishes. pnpm's version is in
  `tools/conformance/package.json` too;
- the Node version, in `tools/conformance/.nvmrc`;
- the images in `.github/scripts/image.sh`, by version and digest: BuildKit, the scanner that writes
  the SBOM and the registry of a run.

## Evaluation

`internal/eval` measures how a model chooses among the tools of the server, and how many tokens
that costs. It compares them with a baseline: `whoami`, the decision tools and one tool for each
operation that reads. The server runs against stand-ins that answer with invented data, so no Permit
account is needed. The tests of the package call no real model: the evaluation runs only when you
start it.

To see what a run is likely to cost, with no key and no call to a model:

```sh
go run ./internal/eval/run -dry-run
```

A run calls the Claude API, which **costs money**. It reads the key from `ANTHROPIC_API_KEY`, sends
it to `api.anthropic.com` only and writes it nowhere:

```sh
go run ./internal/eval/run -max-usd 30 -report report.json > report.md
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-model` | `claude-opus-5-6` | The model. It needs a price in `internal/eval/price.go` |
| `-effort` | `medium` | How hard the model is asked to work; empty leaves it to the model |
| `-runs` | `3` | How often each task runs on each surface |
| `-max-usd` | none | The most that the run may cost. A run that calls a model needs it |
| `-tasks` | all | The ids of the tasks to run, separated by commas |
| `-report` | none | A new file for the whole report, as JSON, saved after every trial. Until the run ends, it says that the run did not end |

`-max-usd` bounds the cost. Before each request, the run counts it at the most that it can cost,
and stops if that could take the run over the bound. It then writes the report of what ran, says
why it stopped and exits with 1, as it does after Ctrl-C. An estimate above the bound says so: to
run everything, raise the bound or run fewer runs or tasks. The JSON report has the calls and the
answers. Read the answers of the refusals: whether an answer declines is guessed from its words.

The `Evaluation` workflow (`eval.yml`) does the same in GitHub Actions, started by hand. It asks
for the bound. The summary of the run is the report, and the artifact `eval-report` is the JSON.

The workflow reads the key from the secret `EVAL_ANTHROPIC_API_KEY` of the GitHub environment
`evaluation`. An administrator of the repository creates that environment and its rule (only the
branch `main`, or a reviewer who approves each run) **before** adding the secret. GitHub creates a
missing environment by itself at the first run, without any rule. Do not store the key as a secret
of the repository, which a workflow on any branch can read. Use a key of a Claude workspace of its
own, with a spend limit.

## Commits and pull requests

- Work on a branch and open a pull request. Pull requests are squash merged.
- Write the subject in the imperative, in at most 72 characters.
- This repository is public. [AGENTS.md](AGENTS.md) says what text in it must not contain.

There is no release process yet, as 2.0 has nothing to release.
