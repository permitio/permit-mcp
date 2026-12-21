# Contributing

Thanks for helping. Open an issue to discuss a larger change before you start. Report
vulnerabilities as [SECURITY.md](SECURITY.md) describes, not in an issue. Everyone who takes part
follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## Set up

You need [uv](https://docs.astral.sh/uv/) 0.13.4 or newer on `PATH`. `pyproject.toml` requires
it, and the hooks run `uv run --locked` and `uv lock --check` with the `uv` they find on `PATH`.
uv installs the Python the project needs (3.11 to 3.15). Install Node from `.nvmrc`,
Corepack, ShellCheck and shfmt for the repository checks. Run
`pnpm audit --audit-level=moderate` and `pnpm install --frozen-lockfile --ignore-scripts`
in `.github/scripts` to install the notification tools.

```shell
uv sync --locked --all-packages  # the project and the dev tools, as uv.lock pins them
uv run --no-sync prek install              # run the hooks on every commit
uv run --no-sync prek run --all-files      # every hook on every file
uv run pytest                    # the offline tests
```

prek, ruff, mypy, typos and pytest come from `uv.lock`, so you run the versions CI runs. The hooks
are in `.pre-commit-config.yaml`: file checks, ruff (lint and format), mypy (strict), typos, a
`uv.lock` drift check, actionlint, zizmor and shellcheck.

The tests of the CI scripts (`.github/scripts/test_*.py`) also need
[mikefarah yq](https://github.com/mikefarah/yq) v4 on `PATH`:

```shell
uv run --locked --only-dev pytest -c .github/scripts/pytest.ini -q .github/scripts
```

## Tests

- The offline tests run against local mock servers of the Permit API and PDP. They never contact
  Permit, and need no API key.
- A test must not skip: CI fails a run in which any test skipped or no test ran.
- `tests/test_tools_wire.py` pins the exact requests each tool sends. A new tool needs a case
  there; `test_every_tool_has_a_case` fails until it has one.
- `tests/test_docs.py` checks the README's tools and configuration tables against the code, and
  type-checks every Python block in the README and the upgrade guide with mypy. When you add a
  tool, change a tool's first sentence, or add or change a setting, update the README. A block
  that shows 0.1 code is marked with `<!-- docs-check: skip, 0.1 code -->` on the line before it.
- `tests/test_server.py` fails when a tool or one of its arguments has no description, or a
  public function, class or method has no docstring.
- `tests/snapshots/surface.json` holds what clients and hosts build on: every tool as an MCP
  client lists it (description, input and output schemas, annotations), `permit_mcp.__all__`,
  and the signatures of `create_server`, `bound_user`, `access_token_subject`, `PermitTools`
  and `Settings`. `tests/test_surface.py` fails with a diff when the code differs from it.
  After an intended change, rewrite it, and commit it with the change:

  ```shell
  UPDATE_SNAPSHOT=1 uv run pytest tests/test_surface.py
  ```

  The `highest` test legs install the newest mcp and pydantic the ranges allow. When
  `test_surface.py` fails on those legs only, a new mcp or pydantic release changed the schema
  text clients see. Review the diff, then update the snapshot as above.

  On a pull request, CI compares it with the copy in the base the pull request was merged into
  and lists each change in the job summary, labelled BREAKING or non-breaking by
  `.github/scripts/surface_diff.py`, whose docstring has the rules. Breaking changes are a
  warning for now. To compare two snapshots yourself:

  ```shell
  git show origin/release/v1:tests/snapshots/surface.json >/tmp/base-surface.json
  python3 .github/scripts/surface_diff.py /tmp/base-surface.json tests/snapshots/surface.json
  ```

### The consumer fixture

`tests/consumer/consumer.py` uses the public API as a host would: every name in
`permit_mcp.__all__` (`tests/test_consumer_fixture.py` checks that), and, in `misuses()`, lines
that must stay errors, each marked `# type: ignore[<code>]` with the exact mypy code. The
`package` job type-checks it against the wheel it built, installed with its dependencies in a
fresh Python 3.11 environment, never against `src/`; the root mypy configuration leaves it out.
The check is strict, with `warn_unused_ignores` and the error codes `pyproject.toml` enables. It
fails when a line a host could write stops type-checking, and when a misuse starts to: its
ignore is then unused. To run it locally:

```shell
uv build --no-sources --wheel --out-dir /tmp/dist
uv run --locked --only-dev .github/scripts/check-consumer-types.sh /tmp/dist
```

When you change the public API on purpose, update the fixture in the same pull request: change
the lines that use it, delete a misuse line that the new API accepts, and add one for a misuse
it should refuse. When you add an export, import it from `permit_mcp` at the top of the fixture
and use it.

### Mutation tests

Mutation testing is optional. The separate **Mutation tests** workflow runs
[mutmut](https://github.com/boxed/mutmut) with an 80% threshold.

- Add the `mutation-test` label to a pull request to check the lines it adds or changes
  in `src/permit_mcp`. The check repeats on new pushes and when the PR reopens.
  Remove the label to stop future runs.
- For the whole package, run the gate locally, as shown below. The workflow cannot be started
  by hand on this branch (see [the `release/v1` branch](#the-releasev1-branch)).

The job summary shows surviving mutants as diffs. Add a test that catches the changed
behavior. For an equivalent mutant, mark the line with `# pragma: no mutate` and explain
why in the pull request.

To check changes against `release/v1` locally, or run the whole package, use either command.

```shell
uv run --locked python .github/scripts/mutation_gate.py --base origin/release/v1 --threshold 80 --workers 4
uv run --locked python .github/scripts/mutation_gate.py --all --threshold 80 --workers 4
```

The gate deletes mutmut's working directory `mutants/` before each run. The Actions job
allows 45 minutes for mutmut and limits each worker to 3072 MiB of address space.
Only Linux enforces the memory limit.

## The API reference site

<https://permitio.github.io/permit-mcp/> is built from `mkdocs.yml` with
[Zensical](https://zensical.org) and mkdocstrings-python, which the `docs` dependency group pins.
It holds the README, the upgrade guide, the embedding API rendered from the docstrings
(`docs/reference/api.md`), and a Tools page that `scripts/docs_pages.py` writes from the tools a
real server lists, along with `llms.txt`. Beside the `index.html` of each page whose source is
Markdown (the README, the upgrade guide and the Tools page) the site serves that Markdown as
`index.md`, which `llms.txt` links. The embedding API page is rendered from docstrings, so it
has no copy, and `llms.txt` links its HTML. Guides stay on
[docs.permit.io](https://docs.permit.io/ai-security/access-request-mcp/overview).

```shell
uv run --group docs python scripts/docs_pages.py pages   # write the Tools page and llms.txt
uv run --group docs zensical serve                       # preview at http://localhost:8000
.github/scripts/build-docs.sh   # the CI check: build into site/, with the Markdown copies
```

`build-docs.sh` fails when `docs_pages.py` sees other tools than `TOOL_NAMES`, and on any line
a clean build does not print. That takes in Griffe's warnings about a docstring it cannot parse,
which `zensical build --strict` prints but lets pass, as well as unresolved cross-references and
broken links or anchors. It builds with `--clean`, because a cached build does not repeat the
warnings of the pages it reuses. Zensical ignores the nav and absolute-link settings of
`validation` in `mkdocs.yml`, and drops a page whose snippet include is missing without a word,
so `.github/scripts/check_site.py` then checks what was built: every `nav` page has its HTML
file and, but the embedding API page, its `index.md` copy, every Markdown file in `docs/` is in
`nav`, no `href` or `src` starts with `/` outside the site's path (`/permit-mcp/`), and every
`--8<--` include names a file that exists.

The config stays in `mkdocs.yml` so that MkDocs with Material for MkDocs can build the site if
Zensical cannot. When you add a page, add it to `nav` in `mkdocs.yml` and to `PAGES` in
`scripts/docs_pages.py`; `tests/test_docs_pages.py` checks that they match, and that the API
page documents every name the package exports.

`.github/workflows/pages.yml` builds and deploys the site after `release.yml` verifies the
release on PyPI. Pages requires a `vX.Y.Z` tag for a published full GitHub release.

To retry a failed deployment, open the release's run in Actions and re-run the `build` job under
`Publish the API reference`; GitHub then re-runs `deploy` too. Every Pages build checks that
PyPI still serves both the wheel and sdist and neither file is yanked. When `deploy` failed,
"Re-run failed jobs" is not enough: it re-runs `deploy` alone, which fails because it would reuse
the previous attempt's checks. GitHub allows re-runs for 30 days after the run. After that there
is no way to redeploy that release's site; the next release deploys its own. The Pages workflow
cannot be started by hand on this branch (see [the `release/v1` branch](#the-releasev1-branch)).

Before the first release, a repository owner must complete these steps.

1. In Settings, Pages, set the source to "GitHub Actions". That creates the `github-pages`
   environment with a deployment rule for the default branch.
2. In Settings, Environments, `github-pages`, under deployment branches and tags, REMOVE that
   default-branch rule, and add the one tag rule `v*`. No other rule: the site deploys from
   release tags only.

## What CI runs

The `CI` check passes only when every job below succeeded, apart from the advisory `e2e` and
`e2e-pdp-latest`. Only pull requests run `dependency-review`. On other events
CI accepts its skip with a notice. `e2e` and `e2e-pdp-latest` run in CI's weekly and
manual runs only; elsewhere, including the run a release calls, CI accepts them as skipped,
with a notice. In CI's weekly and manual runs a skipped `e2e` or `e2e-pdp-latest` fails CI,
since there it means the job's `if:` broke; a failed one is a warning only, printed for each
job apart.

| Job | What it runs |
| --- | --- |
| `prek` | `uv run --locked --only-dev prek run --all-files`, with a count of the hooks that passed, and a check that `CI` needs every job |
| `tests` | `python -m pytest -q -W error` on Python 3.11 to 3.15, installed from the ranges in `pyproject.toml` at their newest (`highest`) and lowest (`lowest-direct`) versions, and on 3.13 from `uv.lock` (`uv sync --locked`); then a check that no test skipped. The `uv.lock` leg also runs the API coverage report (below), and on a pull request lists the surface snapshot's changes against the base branch |
| `package` | `uv build --no-sources`, a check of the wheel and sdist contents and of the wheel's metadata against `pyproject.toml` (`check_dist.py`, as the release runs it), the `permit-mcp` command from the installed wheel, which must exit 2 without configuration, and `check-consumer-types.sh`: mypy on `tests/consumer/consumer.py` against the installed wheel (see [the consumer fixture](#the-consumer-fixture)) |
| `docs` | `.github/scripts/build-docs.sh`: builds the API reference site, fails on any warning, and checks what was built with `check_site.py` (see [the API reference site](#the-api-reference-site)) |
| `example` | The food-ordering example (`examples/food-ordering-system`), a workspace member sharing the root `uv.lock`: `uv sync --locked`, ruff (the root's configuration), mypy (the example's strict configuration) and its offline tests, then a check that no test skipped |
| `audit` | Trivy on the runtime dependency trees (newest and lowest), the dev tree, the docs tree (the `docs` group), the release tree (the `release` group, which `verify` runs) and the example's tree; fails on a fixable HIGH or CRITICAL advisory. In the run `release.yml` calls, the dev, docs, release and example trees are reported but do not fail it (the `gate-dev-tree` input) |
| `audit-scripts` | `uv run --locked --only-dev pytest -c .github/scripts/pytest.ini -q .github/scripts` |
| `dependency-review` | GitHub's dependency review; fails a pull request that adds a dependency or action with a HIGH or CRITICAL advisory |
| `workflow-hardening` | actionlint, and zizmor with its online audits |
| `gitleaks` | gitleaks on the whole history |
| `e2e` | The end-to-end suite against Permit and a pinned PDP container (below), then a check that no test skipped, with the secrets of the `e2e` environment; then the API coverage report with its end-to-end column filled (below), and the suite's request record as the `e2e-api-record` artifact. Advisory: when it fails, CI passes and prints a warning. Weekly and manual runs of CI only |
| `e2e-pdp-latest` | The container PDP's tests (`-m e2e -k container_pdp`) against `permitio/pdp-v2:latest` instead of the pinned image (`PERMIT_E2E_PDP_IMAGE`), then a check that no test skipped, with the same secrets. It shows a PDP release that breaks them, or changes `POST /allowed` in its spec, before the pin moves. A job of its own, so CI and Slack report its result apart from `e2e`'s; it waits for `e2e` (one concurrency group). Advisory, weekly and manual runs of CI only |

CI's weekly run each Monday, and a manual run, also post to Slack: the audit result, CI's
result, and the `e2e` and `e2e-pdp-latest` results, each on its own line.

### End-to-end tests

`tests/e2e` runs every tool against the real Permit API and cloud PDP, and `check_permission`
against a PDP container too, so it needs [docker](https://docs.docker.com/get-started/get-docker/)
on `PATH`. A plain `uv run pytest` deselects it (`addopts = ["-m", "not e2e"]` in
`pyproject.toml`); deselected tests are not skipped tests, so the offline runs' no-skip check
still holds. Select it with `-m e2e`:

```shell
PERMIT_E2E_PROJECT_API_KEY=permit_key_... PERMIT_E2E_PROJECT_ID=<project id or key> \
  uv run pytest -m e2e tests/e2e
```

- The key is a project-level API key with write access to the project (editor or admin).
  Run the suite against a Permit project of your own, kept for these tests and holding
  nothing else: it creates a scratch environment, `mcp-e2e-<run id>`, in it, and deletes that
  environment, with everything in it, when the run ends, after a failure too; a 404 counts as
  deleted. When that delete fails after a failure, the run still reports the first failure,
  with the delete's error logged and added to it as a note.
- Before it creates its own, the suite deletes every `mcp-e2e-*` environment of the project
  older than an hour: what a run killed before its teardown left behind. A run lasts well
  under an hour, so it never deletes one in use.
- Set `PERMIT_E2E_API_URL` and `PERMIT_E2E_PDP_URL` together. Use two loopback addresses
  for local fixtures or two custom HTTPS endpoints for a dedicated service. Leaving both
  unset selects the Permit Cloud pair. The suite rejects mixed local and remote endpoints
  before creating or cleaning up any environments. The container PDP also needs to reach
  the API from inside its container.
- `PERMIT_E2E_PDP_IMAGE` runs another PDP image than the pinned one, as the
  `e2e-pdp-latest` job does with `permitio/pdp-v2:latest`. Every test that uses the container
  PDP has `container_pdp` in its name, so `-k container_pdp` selects them;
  `tests/test_e2e_pdp.py` checks that.
- With either variable unset, or docker not on `PATH`, `pytest -m e2e` exits 2 before any test
  starts, and before any request or container, saying the suite did not run.
- In the environment, the suite builds a `document` resource type with one instance, six
  users (a requester for each kind of element, and a reviewer; and for the container PDP's
  tests, a requester for each kind of element and a user who requests nothing), a ReBAC and
  an RBAC User Management element, and an Approval Management element.
  `tests/e2e/scratch.py` describes them. The world's own helpers are tested offline, in
  `tests/test_e2e_scratch.py`.
- The container PDP is `PDP_IMAGE` in `tests/e2e/pdp.py`, pinned by version and by the digest
  of that version's multi-arch image index, so a new PDP release does not change what the
  suite runs against:
  `permitio/pdp-v2:v0.9.15@sha256:720031733fc918f053a5d4e72225324d246cbc72136ff62180cbee8f491af44e`.
  `.github/api-specs/pdp.source.json` names the same image as the source of the PDP
  inventory, and `.github/scripts/test_api_coverage.py` fails when the two differ. To move the
  pin, see [moving the PDP pin](#moving-the-pdp-pin). Once the world is built, the session
  runs it with the scratch environment's key (handed to docker in its environment, never on its
  command line), published on `127.0.0.1` at a port docker picks, and waits up to 5 minutes
  for it to answer 200 on `/healthy`. It removes the container before it deletes the
  environment, after a failure too. When the PDP does not get healthy, or a test that used it
  fails, the run prints the PDP's log, without its health checks. A run killed before its
  teardown leaves the container `mcp-e2e-<run id>-pdp` running; remove it with
  `docker rm --force`. The helpers are tested offline, with a stand-in docker, in
  `tests/test_e2e_pdp.py`.
- The last container test reads the OpenAPI document the running container publishes at
  `/openapi.json` (pdp-v2 serves it without a token, from the PDP's decision service) and runs
  `api_coverage.py compare pdp` on it: the document's in-scope operation, `POST /allowed`,
  must match `.github/api-specs/pdp.json` in every field the inventory keeps (operationId,
  tags, deprecated flag, parameters and request body). When they differ it fails with each
  difference and a unified diff of the two inventories.
- The world's setup retries a 429 after its Retry-After, and the tests retry a tool call
  Permit answered with 429. The server itself never retries. Waits for the PDP are bounded by
  elapsed time.

In CI the `e2e` and `e2e-pdp-latest` jobs read the two variables from the secrets of the `e2e`
GitHub environment, which only `main` and `release/v1` may deploy to (see
[Repository setup](#repository-setup)), so a workflow pushed on any other branch never receives
them. Pull requests never run them: their code would run with the project's
key. Runs and the two jobs wait for each other, so one project is never used by two runs at a
time; in CI the run id in the environment's key is the workflow run's id, attempt and job. `e2e`
and `e2e-pdp-latest` share that one concurrency group, and GitHub keeps one pending
job per group, so a manual run that overlaps the weekly run can cancel a job that was waiting; that job then shows as cancelled, which CI reports as an
advisory warning, not as a skip. The scratch environment's API key is masked in the log as
soon as it is read.

### API coverage report

`.github/scripts/api_coverage.py report` lists which Permit API and PDP operations the offline
tests send. With `PERMIT_MCP_API_RECORD=<file>` set, the tests write one JSON line per request
(method, origin, path, status and test id; no query, header or body), and beside it
`<file stem>.origins.json`, which maps the origin of each test server to the APIs it serves. A
test that sends to a server of its own declares it with `tests.api_record.note_origin`. The
report matches each request that got a response against the in-scope inventories of its
origin's APIs in `.github/api-specs/`, and reads the scope and the reasons from
`.github/scripts/api_coverage_allowlist.json`:

- In scope are the operations the server calls, plus every operation of the Access Requests
  (EAP) and Operation Approval (EAP) tags. Every other operation is out of scope, for the one
  reason in `out_of_scope`.
- An in-scope operation no test sends needs an entry in `operations`, with status `untested`
  (the server calls it) or `missing` (no tool does), and a reason.
- A request that matches no in-scope operation of its API, such as
  `POST /v2/auth/elements_login_as`, which the public spec does not list, needs an entry in
  `sdk_only` with its API and a reason.

A request that got no response (refused, timed out) counts for nothing. The report fails on an
in-scope operation no test sends and no entry explains, on a request no in-scope operation or
`sdk_only` entry explains, and on a stale entry. To run it locally:

```shell
PERMIT_MCP_API_RECORD=/tmp/api-record.jsonl uv run pytest
python .github/scripts/api_coverage.py report \
  --spec control-plane=.github/api-specs/control-plane.json \
  --spec pdp=.github/api-specs/pdp.json \
  --allowlist .github/scripts/api_coverage_allowlist.json \
  --record /tmp/api-record.jsonl --origins /tmp/api-record.origins.json
```

Each in-scope operation has a stage: `EAP` when one of its tags ends in "(EAP)", otherwise
`deprecated` when the spec marks it deprecated, otherwise `GA`. The report counts covered,
untested and missing operations per API and stage, and lists each operation's stage.

The "Exercised end to end" column says whether the end-to-end suite got a 2xx answer from an
operation. The suite records its requests the same way when `PERMIT_MCP_API_RECORD` is set; its
fixtures declare the Permit API, the cloud PDP and the container PDP as origins. A 3xx, 4xx or
5xx answer, or none, does not count (the server never follows a redirect, and reports a 3xx as
an error), and the end-to-end record never makes a finding. Without
`--e2e-record` and `--e2e-origins` the column says "not run", as in the `tests` job. The `e2e`
job fills it: it records the suite to `e2e-record.jsonl`, runs the offline suite with a record
of its own (the same tests from the same `uv.lock` as the `tests` job's locked leg, so the job
does not wait for, or depend on, the tests matrix), runs `ci-steps.sh e2e-coverage` on both
against the committed inventories, and uploads the end-to-end record and its origins file as
the `e2e-api-record` artifact. To fill the column locally:

```shell
PERMIT_MCP_API_RECORD=/tmp/e2e-record.jsonl PERMIT_E2E_PROJECT_API_KEY=... \
  PERMIT_E2E_PROJECT_ID=... uv run pytest -m e2e tests/e2e
python .github/scripts/api_coverage.py report ...as above... \
  --e2e-record /tmp/e2e-record.jsonl --e2e-origins /tmp/e2e-record.origins.json
```

When a tool starts calling an operation outside the scope, add it to the scope in the allowlist
and refresh the snapshot; until then the report fails on the test that sends it. When a tool
starts calling an operation that is already in scope, delete its `missing` entry; otherwise the
report flags the entry as stale.

#### Refreshing the snapshots

The inventories hold only the in-scope operations, each with its method, path template,
operationId, tags, deprecation flag, parameter names, locations and required flags, plus
the request body schema identifier for the first media type. This comparison cannot detect
changes inside a referenced schema or changes to response shapes. The control-plane source
file dates the base snapshot. Four additional metadata reads (`get_elements_config`,
`get_resource`, `get_tenant` and `get_user`) use the December 8, 2026 inventory from
[permit-python](https://github.com/permitio/permit-python/blob/6f05bc5e/.github/api-specs/control-plane.json)
and the corresponding API route definitions.
Pull requests read only the committed inventories. The weekly and manual runs download the live
control-plane spec, write its in-scope inventory, fail on any in-scope operation that was added,
removed or changed in any of those fields, and upload the new inventory as the
`control-plane-spec` artifact. When the change is expected, refresh the snapshot, update the
allowlist to match, and commit both:

```shell
curl --fail --silent --show-error --output /tmp/openapi.json https://api.permit.io/v2/openapi.json
python .github/scripts/api_coverage.py snapshot control-plane /tmp/openapi.json \
  --allowlist .github/scripts/api_coverage_allowlist.json \
  --source https://api.permit.io/v2/openapi.json
```

`snapshot` refuses a spec with fewer operations than its minimum, and writes
`.github/api-specs/control-plane.json` and `control-plane.source.json` (the URL and the date).
Rerun it whenever the scope in the allowlist changes. The PDP inventory (`pdp.json`) holds
`POST /allowed` as the pinned PDP image publishes it; its `.source.json` names that image by
version and digest. No CI run rewrites it: the e2e suite compares it with the running pinned
container's `/openapi.json` (see [end-to-end tests](#end-to-end-tests)).

#### Moving the PDP pin

The pin is in two files, which must name the same image: `PDP_IMAGE` in `tests/e2e/pdp.py`, and
`source` in `.github/api-specs/pdp.source.json`, beside the inventory taken from that image.

1. Take a pdp-v2 release at least 7 days old, and the `digest` of its tag from
   `https://hub.docker.com/v2/repositories/permitio/pdp-v2/tags/<tag>`. The pin is
   `permitio/pdp-v2:<tag>@<digest>`.
2. Set `PDP_IMAGE` to it.
3. Write the inventory from that image's own document. The PDP serves `/openapi.json` once it
   runs with an environment's API key; run it locally with a key of an environment kept for
   tests, then snapshot what it publishes, with the pin as the source:

   ```shell
   PDP_API_KEY=permit_key_... docker run --rm --detach --name pdp-pin --env PDP_API_KEY \
     --publish 127.0.0.1:7766:7000 permitio/pdp-v2:<tag>@<digest>
   until curl --fail --silent --output /dev/null http://127.0.0.1:7766/healthy; do sleep 5; done
   curl --fail --silent --show-error --output /tmp/pdp-openapi.json \
     http://127.0.0.1:7766/openapi.json
   docker rm --force pdp-pin
   python .github/scripts/api_coverage.py snapshot pdp /tmp/pdp-openapi.json \
     --allowlist .github/scripts/api_coverage_allowlist.json \
     --source permitio/pdp-v2:<tag>@<digest>
   ```

   `snapshot` writes `pdp.json` and `pdp.source.json`. To check the committed inventory
   against a document without rewriting it:

   ```shell
   python .github/scripts/api_coverage.py compare pdp /tmp/pdp-openapi.json \
     --inventory .github/api-specs/pdp.json \
     --allowlist .github/scripts/api_coverage_allowlist.json
   ```

4. Run the CI script tests (`test_api_coverage.py` checks that the two files name one image)
   and the e2e suite, and commit `tests/e2e/pdp.py`, `pdp.json` and `pdp.source.json`
   together. When the new inventory changes `POST /allowed`, check that `permit_api.py` still
   sends what it accepts.

The weekly `e2e-pdp-latest` job runs the same comparison against `permitio/pdp-v2:latest`, so
a change to `POST /allowed` in a newer release shows there first.

### Adding a CI job

Add every new job to the `needs` of the `CI` job, and set `EXPECTED_JOBS` in its "Check the
needed jobs" step to the number of jobs in `needs`. The `prek` job fails when a job is missing
from `needs` or `EXPECTED_JOBS` is wrong. When you add or remove a hook, change `EXPECTED_HOOKS`
in the `prek` job. A job that needs more than `contents: read` also needs that permission
granted by the `ci` job in `release.yml` (see [Releases](#releases)).

## Dependencies

`[tool.uv]` sets `exclude-newer = "7 days"`: `uv lock` ignores releases younger than 7 days, and
Dependabot waits as long. To take a security fix that is younger than that, admit that one
package under `[tool.uv]`:

```toml
[tool.uv]
exclude-newer-package = { <package> = false }
```

Then run `uv lock --upgrade-package <package>` and commit both `pyproject.toml` and `uv.lock`.
Remove the entry once the release is older than 7 days.

The example is a workspace member. Run `uv lock` from the root after changing either
manifest and commit the shared `uv.lock`. Run the example tests from its directory.

## The `release/v1` branch

This is the 1.x line. Version 2.0 is being built on `main`, the default branch, and
shares no code with it. Branch from `release/v1` and open pull requests into it.
GitHub limits what runs on a branch that is not the default one:

- The `schedule` triggers in `ci.yml` and `security.yml` do not fire here. `v1-weekly.yml` on
  `main` starts both workflows on `release/v1` every Monday; that is the weekly run this guide
  means. To start one yourself, use Actions, CI or Security report, Run workflow, and choose
  `release/v1`.
- A workflow can be started by hand only while `main` has a workflow file with the same
  name and a `workflow_dispatch` trigger. `main` has no `release.yml`, `pages.yml` or
  `mutation.yml`, so those three cannot be started by hand. Their other triggers work: a
  published release, the release's own call to Pages, and the `mutation-test` label.
- Dependabot reads its configuration from `main` only, where the entries for this branch
  set `target-branch: release/v1`. It raises security updates for the default branch
  only, so the audit in CI is what reports an advisory in this branch's dependencies.

## Pull requests

- Keep one logical change per commit, with an imperative subject of at most 72 characters.
- Run `uv run --no-sync prek run --all-files` and `uv run pytest` before you push.
- Describe what the change does. Add a line to `CHANGELOG.md` for a change users see.
- This repository is public: no internal links, hostnames or customer names in code, commits or
  pull requests.

## Releases

`.github/workflows/release.yml` publishes to PyPI when a maintainer publishes a GitHub release.
It holds no PyPI token: PyPI accepts the upload through trusted publishing, from this
repository, that workflow file and the `pypi` environment only. Each job needs the one before
it, so a failure stops the release before anything is uploaded.

| Job | What it does |
| --- | --- |
| `tag` | Fails a pre-release, a tag other than the whole string `v` + the version in `pyproject.toml` (such as `v1.2.3`), and a tag whose commit is not on `release/v1` |
| `CI` | Runs `ci.yml` in full on the tagged commit, with `gate-dev-tree: false`: an advisory in the dev, docs, release or example tree is reported but does not hold up a release |
| `build` | Runs `uv build --no-sources` once, with uv pinned by version and checksum and no cache. `check_dist.py` checks that the files ship only the package and the wheel declares the name, version, `requires-python` and dependencies of `pyproject.toml` |
| `scan` | `audit-deps.sh`; fails on a fixable HIGH or CRITICAL advisory in the runtime trees (newest and lowest versions); the dev, docs, release and example trees are in its summary only |
| `publish` | Waits for a reviewer to approve the `pypi` environment, checks that the `dist` artifact `build` uploaded holds exactly the tag's wheel and sdist, and uploads them with PEP 740 attestations |
| `verify` | After `publish`: waits up to 15 minutes for PyPI to serve the version, downloads its wheel and sdist, checks that they are the files `build` made (SHA-256), verifies the PEP 740 attestations PyPI holds for each against this repository, `release.yml` and the `pypi` environment with `pypi-attestations verify pypi` (the `release` dependency group in `uv.lock`), and runs `permit-mcp` from PyPI's wheel in a fresh environment with an empty environment, which must exit 2 (`.github/scripts/verify-release.sh`) |
| `docs` | After `verify` passes, runs `pages.yml` to build the API reference site from the tag and deploy it to GitHub Pages (see [the API reference site](#the-api-reference-site)) |

There is no dry run of this workflow on 1.x, because it cannot be started by hand (see
[the `release/v1` branch](#the-releasev1-branch)). A CI run on `release/v1` covers the same build
and scan: `package` builds the files and runs `check_dist.py`, and `audit` scans the dependency
trees. Only a release runs the `tag` check and builds with the uv that `release.yml` pins by
checksum. In a called run `github.workflow` is the caller's name, so `ci.yml`'s live-spec drift
check and Slack notification, which run when it is `CI`, do not run in a release.

`release.yml` calls `ci.yml` and `pages.yml`, and GitHub refuses the whole release run when a
called job asks for a permission the calling job does not grant. `test_workflows.py` fails when
one is missing, and when a calling job grants more than the workflow it calls asks for. The uv
version in `release.yml` is the one `uv.lock` pins; change them together.

### Cutting a release

1. In a pull request, set the version with `uv version X.Y.Z` (it updates `uv.lock` too), and
   change the `CHANGELOG.md` heading from `X.Y.Z (unreleased)` to `X.Y.Z (YYYY-MM-DD)`, the
   release day. Merge it.
2. Wait for `CI` to pass on `release/v1`. To check the files yourself first, build them locally:

   ```shell
   uv build --no-sources --out-dir /tmp/release-dist
   uv run --no-project --python 3.11 python .github/scripts/check_dist.py /tmp/release-dist pyproject.toml
   ```

3. Create a GitHub release from `release/v1` with a new tag `vX.Y.Z`, the `CHANGELOG.md`
   section as its notes, and publish it as a full release. A draft starts nothing, and `tag`
   fails a pre-release.
4. When `tag`, `CI`, `build` and `scan` have passed, a reviewer approves the `pypi` deployment
   in the run. Rejecting it ends the release with nothing uploaded.

A published tag is not moved. When a job before `publish` fails for a reason a re-run fixes,
re-run it from the Actions page. When the release itself is wrong, fix it on `release/v1` and
release the next patch version. Do the same when `publish` fails part-way, after uploading one
of the two files: PyPI never accepts a file name twice, even after the file is deleted.

`verify` runs once the files are public, so it cannot hold them back. When it exits 2, PyPI did
not serve the version within 15 minutes, or a download or a tool failed: that is no verdict, so
re-run the job. When it exits 1, PyPI serves other files than `build` made, a file's
attestations are missing, from another publisher or do not verify, or the wheel's `permit-mcp`
does not run: yank the release on PyPI (the project's Manage page, Releases, Options, Yank),
find out why, and release the next patch version.

### Repository setup

Done once by a repository owner, outside this repository:

- **PyPI trusted publisher.** permit-mcp is not on PyPI yet, so add a pending publisher in the
  PyPI account's Publishing settings: project `permit-mcp`, owner `permitio`, repository
  `permit-mcp`, workflow `release.yml`, environment `pypi`. A pending publisher does not
  reserve the name: anyone can register `permit-mcp` until the first upload, so cut 1.0.0
  soon after registering it. The first upload creates the project with this as its trusted
  publisher, and makes the account that registered it the project's sole owner. Then add the
  project to the Permit.io organization on PyPI (or add the other maintainers as owners), and
  keep 2FA required on every owner account; uploads come from trusted publishing only, so no
  API token is needed. Renaming the repository, the workflow file or the environment stops
  releases until the publisher is changed to match.
- **The `pypi` environment** (Settings, Environments): required reviewers (the maintainers),
  with self-review prevented and administrator bypass off; deployment branches and tags set to
  selected ones, with the one tag rule `v*`. It holds no secrets.
- **GitHub Pages and the `github-pages` environment**: see
  [the API reference site](#the-api-reference-site).
- **The `e2e` environment** (Settings, Environments, new environment `e2e`): deployment
  branches set to selected ones, with the rules `main` and `release/v1`, and no required
  reviewers (a reviewer would hold every weekly run, and CI and its Slack report with it). Create a
  Permit project for the end-to-end suite that holds nothing else: before each run the suite deletes
  every `mcp-e2e-*` environment in it older than an hour. Then create a project-level API key in
  it with write access (editor). Anyone with write access to this repository can run CI by hand
  on `release/v1` (Actions, CI, Run workflow), and that run runs the suite against the project with
  this key. Add `PERMIT_E2E_PROJECT_API_KEY` (the key) and
  `PERMIT_E2E_PROJECT_ID` (the project's ID or key) as secrets of the `e2e` environment, not as
  repository secrets. Until the secrets are set, the job fails, saying the suite did not
  run, and CI shows its advisory warning.
- **A release-tag ruleset** (Settings, Rules, Rulesets, new tag ruleset): active, targeting
  `v*`, restricting creations, updates and deletions, with the maintainers on the bypass list.
  Only they can create, move or delete a version tag.
