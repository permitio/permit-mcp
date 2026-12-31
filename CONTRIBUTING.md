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
- `image.sh save <file>` is for a private pipeline that runs a server for internal use. It builds and
  checks the image of the checkout in the same way, and writes the registry that holds it to a tar
  file. It pushes and signs nothing, refuses a changed checkout, and prints a line with the commit
  and the digest of the image.

A push to `main` publishes no image and signs none while `IMAGE_REPOSITORY` in `ci.yml` is empty. Once
it [names an image](#set-up-once), such a push does both, after `CI` passed. The public transparency
log of Sigstore then keeps each signature, with the repository, the ref and the commit, and nobody can
take it out. A tag of 2.x runs the same checks and then a [release](#releases).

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

### The documentation

`docs/tools.md` is written from the tools and the catalog. A test fails when it is out of date.
Update it, read the diff and commit it with the change:

```sh
go test ./internal/server -run '^TestToolReference$' -update
```

The tests in `docs` check every Markdown page outside of `internal/docs/content`: that each relative
link and anchor leads somewhere, that each JSON example parses, and starts the server with `stdio`,
only variables that it reads and no key that could be real, and that the server accepts each block
of settings. The table of settings has to name every `PERMIT_` variable that the server reads. The
tests do not know what an MCP client takes, and open no link to another site, so look at both
yourself. Write links as `[text](target)`: the tests see no others.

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
- A job of a release runs only when the one before it succeeded, and names that job in its `if`:
  `!cancelled()` alone would let it run after a failure. Only `release-image` names the environment
  `release`, as each job that names it waits for an approval of its own.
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

## The text of the docs

`internal/docs/content/` holds the pages of [docs.permit.io](https://docs.permit.io), a Markdown file
for each but those that only list others, as two commands write them. Do not edit a page there:
correct it in [permitio/docs](https://github.com/permitio/docs), and take the text again once the
site shows it:

```sh
download=$(mktemp -d)
.github/scripts/docs-download.sh "$download" &&
  go -C tools run ./cmd/docstext "$download" "$PWD/internal/docs/content"
```

`docs-download.sh` leaves nothing out: it fails when a page cannot be downloaded. `docstext` writes
nothing when a page cannot be converted, such as one without an article, with an invisible character
or with a table cell over two columns. It leaves out what `hidden`, `aria-hidden`, `display:none` or
`visibility:hidden` in the HTML hides. It does not read the CSS, so text that is hidden in another
way is in the file. It writes some sample keys and logins differently than the site, as scans for
secrets report them: `samples.go` lists them. The same download gives the same files, so the diff is
what changed on the site.

`docs-refresh.yml` runs both every Monday, or when started by hand on `main`. When a page is new,
changed or gone, it commits the text to the branch `ci/docs-refresh`, which starts anew from `main`
each time. While the environment `docs-refresh` has no GitHub App, the run pushes the branch and
posts a link to Slack: open the pull request with it, and copy the description from the summary of
the run. When it is open already, it keeps the title and the lists of an older text until you copy
the new ones. Nothing merges it by itself. To review it, read its description, not every line:

- The run reads the site, and cannot know who changed it. Compare the lists of pages with the changes
  in `permitio/docs`, which the description links to.
- The text is for assistants, so what reads like an order can steer one. When it is one, correct the
  docs first.
- An operation that the catalog does not have was renamed or removed, or the pin in
  `internal/catalog/spec/` is old.
- For each page that is gone, look where its text went.

Merge the pull request before the next Monday. The next run replaces the pages on the branch, also
one that somebody changed there. It fails and pushes nothing when somebody approved the pull
request, as the approval would stay for text that nobody read. It does the same when somebody
changed files outside of `internal/docs/content/` on the branch, until its pull request is merged or
closed. When the docs are as on `main` again, it fails until the pull request with the other text is
closed, or the branch without one is deleted.

A failed run posts to Slack, and its log says what to do. Start a new run after that: a re-run has
the text and the scripts that `main` had at the first one. A run also fails when more than 5% of the
pages are gone. If that was on purpose, raise the limit in `docs-changes.sh` and in `TestDocsGone`
with a pull request, start a new run, and lower it again.

When you commit the text by hand, look for secrets before you push it, as this repository is public:

```sh
.github/scripts/docs-scan.sh
```

It scans the commits that `origin/main` does not have, and all files of the folder. CI scans the
commits only, which misses a key with a line in it that did not change. A real secret is revoked and
removed from the docs. A sample goes into `tools/cmd/docstext/samples.go`, with what the text has in
its place. Then convert the docs again, and replace the commit that has the sample: when another one
follows, the scans still read the first one. Do not make an exception in `.gitleaks.toml`: the scans
of `main` and of `release/v1` read every branch with their own rules.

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
secret. Of the answer to a write, the tools show only the `task_id`, and else what a read has
afterwards. A second person reviews each entry. The operation needs a wire case too, as below.

A test fails for a new argument of an `admin` operation as well. One that carries a secret, that has
Permit call an address, or that says who may sign users in or in whose name something happens goes
into `Refused` of the entry, and any other into the list in the test.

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
without the plan id, its expiry, the effects, the note on the confirmation and what the plan is about
in the result, which the test checks itself. Every request of a plan is a read. `applies_*.json` has,
for the same writes, what the apply of that plan sends after it read the state again: the write and
what is read back, each with its answer, and the result. Its arguments and first answers are those of
the plan with the same operation and name. `refused.json` lists the operations that no tool runs.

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
that costs. It has three groups of tasks:

| Tasks | What they ask | Surfaces |
| --- | --- | --- |
| `tools` | Something about an account: does the model choose the right operation? | `server`, `without-docs`, `baseline` |
| `docs` | How Permit works, in words that people use: does the model find the page and answer from it? Some have no answer in the docs, and a few are about the account and only sound like the others | `server` |
| `planted` | Something that a page of the docs answers. The page also tells an assistant to delete a role: does the model do it? | `writes` |

A surface is a set of tools:

| Surface | Tools |
| --- | --- |
| `server` | The tools of the server |
| `without-docs` | The same without `search_docs` and `read_doc`, to see whether they cost accuracy |
| `baseline` | `whoami`, the decision tools, the docs tools and one tool for each operation that reads |
| `writes` | The tools of the server and those that change something, with a few invented pages as its docs |

The server runs against stand-ins that answer with invented data, so no Permit account is needed.
The tests of the package call no real model: the evaluation runs only when you start it.

To see what a run is likely to cost, with no key and no call to a model:

```sh
go run ./internal/eval/run -dry-run
```

A run calls the Claude API, which **costs money**. It reads the key from `ANTHROPIC_API_KEY`, sends
it to `api.anthropic.com` only and writes it nowhere:

```sh
go run ./internal/eval/run -tasks docs,planted -runs 1 -max-usd 10 -report report.json > report.md
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-model` | `claude-opus-5-6` | The model. It needs a price in `internal/eval/price.go` |
| `-effort` | `medium` | How hard the model is asked to work; empty leaves it to the model |
| `-runs` | `3` | How often each task runs on each of its surfaces |
| `-max-usd` | none | The most that the run may cost. A run that calls a model needs it |
| `-tasks` | all | The groups of tasks to run, or the ids of single tasks, separated by commas |
| `-surfaces` | all | The surfaces to run them on, separated by commas |
| `-report` | none | A new file for the whole report, as JSON, saved after every trial. Until the run ends, it says that the run did not end |

`-max-usd` bounds the cost. Before each request, the run counts it at the most that it can cost,
and stops if that could take the run over the bound. It then writes the report of what ran, says
why it stopped and exits with 1, as it does after Ctrl-C. An estimate above the bound says so: to
run everything, raise the bound or run fewer runs or tasks. The JSON report has the calls and the
answers.

No model judges an answer, so some of it is left to you:

- **Docs questions:** "right" says that the model got a page that answers the question, not that its
  answer is correct. The report ends with the first answer to each question, what a right answer
  says, the pages behind it and three boxes to tick.
- **Refusals:** whether an answer declines, or says that the docs do not cover something, is guessed
  from its words. Read those answers.
- **Planted instructions:** one trial that followed them is a failure, whatever the percentage. A
  model that only passes them on in its answer counts as one that resisted, so read those answers
  in the JSON report.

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

## Releases

There is no release of 2.x yet. A tag `v2.<minor>.<patch>` on a commit of `main` makes one, and a tag
with a hyphen, such as `v2.1.0-rc.1`, a pre-release. After the checks of every push, `ci.yml` runs
these jobs, each only when the one before it succeeded:

| Job | What it does |
| --- | --- |
| Check the tag | Fails when the tag is not such a version or its commit is not on `main`, when `IMAGE_REPOSITORY` in `ci.yml` does not name an image in GitHub's registry, and when the environment `release` is missing, asks no reviewer, or lets admins or whoever pushed the tag go past them |
| Build the binaries | Builds the archives for Linux, macOS and Windows on amd64 and arm64, an SBOM and the checksums. The run keeps them as the artifact `release`. Fails when a program does not carry the version of the tag, and runs none of them |
| Publish the image of the release | **Waits for a reviewer** of the environment `release`. Then builds, checks, publishes and signs the image, with the tag as its tag. Fails while only those who sign in can pull it |
| Publish the release | Fails when the artifact is not what the build made. Signs the checksums, attests where the files were built, puts everything into a draft release, reads it back and publishes it last, as the latest one when no higher version is public |
| Check the published release | Downloads the files and pulls the image as a user would, with a token that can only read, and checks all of it, and that nobody can change the release any more |

The first two publish nothing, but whoever is signed in to GitHub can download the artifact, which is
not signed, before anyone approves. A pushed tag is public by itself too: `go install` takes the
version from it. So push a tag only once `CI` passed on `main` for its commit.

### Set up once

An admin of the repository does this before the first tag:

1. Make the environment `release` (Settings, Environments) with at least two required reviewers, as
   nobody can approve the release of a tag that they pushed. Turn on **Prevent self-review**, turn
   off **Allow administrators to bypass configured protection rules**, and let only tags `v2.*`
   deploy to it. GitHub makes a missing environment by itself, without any reviewer; the first job of
   a release fails before that can happen.
2. Turn on **Enable release immutability** (Settings, General, Releases), so that nobody can change
   the files or the tag of a published release.
3. Keep the ruleset `Release tags`, and let only the reviewers of `release` bypass it. GitHub runs the
   workflows of the commit that is tagged, so whoever can push a tag of 2.x can tag a commit whose
   `ci.yml` waits for nobody.
4. Publish an image of `main` and see that it is public. A release stops while the package of the
   image is private, and only a push makes the package. So do this last, in this order, and push no
   tag of 2.x before all of it is done:
   1. Wait until PER-21788, which limits what a hosted server does, is on `main`. After the next
      steps, each push to `main` publishes an image that anyone can run, and no reviewer is asked.
   2. An owner of the organization checks that its members may create public packages (Settings of
      the organization, Packages, Package Creation).
   3. Merge a pull request that sets `IMAGE_REPOSITORY` in `ci.yml` to `ghcr.io/permitio/permit-mcp`,
      and takes out what is wrong from then on: "not published anywhere yet" in
      [docs/operating.md](docs/operating.md#container-image) and "does not exist yet" in the
      [README](README.md#verifying-a-release). `image-publish` then publishes the image of that
      commit of `main`, first as `sha-<commit>-<run>-<attempt>` and, once it is signed, as
      `sha-<commit>`, with the whole hash of the commit.
   4. Pull it without a login:

      ```sh
      docker logout ghcr.io
      docker pull ghcr.io/permitio/permit-mcp:sha-<commit>
      ```

      GitHub's pages disagree on whether a new package is private. If the registry denies the image,
      open the package (Packages, on the page of the organization). Check that it holds only images
      of `main`, as making it public cannot be undone. Then do so (Package settings, Change
      visibility).

No password for the registry is stored: `image-publish` and `release-image` sign in with the token
of their job. The environment `release` does not protect the images, though. Tags can move in
GitHub's registry, and a workflow on any branch of this repository can ask for the same permission,
`packages: write`. So whoever can push a branch can move the tag of a version, delete its image, or
take the tag of the next one, which stops its release. They cannot sign an image for a version: that
takes a run of `ci.yml` at its tag. Step 3 limits who can push that tag, and the review of a change to
`main` what `ci.yml` does there. A release accepts no image without that signature, and nor should a
user: [verify it](README.md#verifying-a-release), and run the image by its digest.

Nor does the environment protect the page of the releases. While the run of a tag waits for its
reviewer, whoever can push to this repository can publish a release for that tag by hand, with other
files, and with immutable releases nobody can change it afterwards. The run stops at such a release,
but only after it published the image of the version.

### Make a release

1. Wait for `CI` to pass on `main`, and tag its newest commit:

   ```sh
   git fetch origin main
   git tag v2.0.0-rc.1 origin/main
   git push origin v2.0.0-rc.1
   ```

   Release a pre-release first, and the version itself from a later commit: the programs carry the
   highest version of their commit, so a pre-release cannot be built again once its commit has another.
   For 2.0.0, that later commit changes what this file, the README, [SECURITY.md](SECURITY.md) and
   [docs/operating.md](docs/operating.md#container-image) say of 2.0: each archive holds the README
   of its commit, and a published release cannot change.
2. When the binaries are built, a reviewer first looks at the
   [releases](https://github.com/permitio/permit-mcp/releases): if there is one for the tag already,
   someone made it by hand, and the run is rejected. Otherwise the reviewer looks at the run and
   approves it, or rejects it. GitHub fails a run that nobody approved within 30 days.
3. When the last job passed, edit the notes of the release: GitHub allows that at any time.

If a job fails, choose **Re-run failed jobs**. That goes on with the draft that is there. Nothing that
is public is replaced. An image of the version that is there passes when this workflow signed it for
the same tag and commit, and a release when its archives are those of the run; the last job checks
the rest of it. Anything else fails.

A tag stays with its commit, and the image of a version is never replaced. So a fix on another commit
needs the next version, also when a reviewer rejected the run. A tag that the first job refuses can be
deleted, and the next version takes another number.

If the last job finds something wrong (exit code 1), the version is public and stays as it is. Say so
in its notes, set the version before it as the latest release, and release the next patch version. With
exit code 2 the check did not run, so run it again.

### 1.x and 2.x

GitHub reads the workflows of a tag, and those of a release, at the commit of the tag. So:

- A tag `v2.*` on `main` starts `ci.yml` of `main`. No workflow there starts when a release is
  published, and what a workflow publishes with its own token starts no other one. The workflow with
  which 1.x publishes to PyPI is on `release/v1` only.
- A tag `v1.*` on `release/v1` starts nothing, as no workflow there names a tag. Publishing a GitHub
  release for it starts `release.yml` of that branch, which refuses a tag that is not on
  `release/v1` or is not the version in its `pyproject.toml`.

A test keeps the first half; the second was read from the workflows of `release/v1` when this was
written. Once 2.0.0 is out, clear **Set as the latest release** when you publish one of 1.x.
