# Contributing

Start from `main` on a feature branch. Use Python 3.13 for development, uv 0.13.15,
the Node release in `.nvmrc` with Corepack, Go for the Gitleaks hook, jq, ShellCheck,
shfmt and actionlint. Run these commands from the checkout root.

```sh
uv sync --locked --all-packages
corepack enable
(cd .github/scripts && pnpm audit --audit-level=moderate && pnpm install --frozen-lockfile)
uv run --locked --all-packages prek install
uv run --locked --all-packages prek run --all-files
uv run --no-sync pytest -q --cov=permit_mcp --cov-branch --cov-fail-under=95
(cd .github/scripts && pnpm test)
actionlint
uv build --no-sources
```

The hooks run Ruff, ty, typos, zizmor, Gitleaks, shell and notification checks.
Use `uv run --locked --all-packages ruff format` to fix Python formatting.
Refresh hooks with `uv run --locked --all-packages prek update --freeze --cooldown-days 7`.
Regenerate `uv.lock` with `uv lock` after changing either Python manifest.

## What to review

- Keep the public tool schemas in `tests/tools.json` aligned with what clients see. Review
  changed inputs, defaults and outputs for compatibility before accepting a snapshot change.
- `tests/operations.json` tracks the resource-instance list, Facts access requests and
  Elements operation approvals in the [control-plane schema](https://api.permit.io/v2/openapi.json).
  The snapshot uses the 2026-10-03 operation inventory. Each unsupported route has a reason.
  Tests match actual outgoing requests to the snapshot and report coverage in the job summary.
- Tests block outbound sockets. The trust-store suite creates a temporary CA and uses loopback.
  Keep live credentials, API responses and private user data out of test fixtures and logs.
- Run `bash .github/scripts/audit.sh` with Trivy 0.77.0 to check both lockfiles and the
  minimum and latest compatible runtime dependencies. Findings return 1. An incomplete
  scan returns 2. Use Gitleaks 8.30.1 and a full clone for `bash .github/scripts/scan-secrets.sh`.
- The notification tests record HTTP calls in memory. The workflow posts only on trusted
  main runs. A clean weekly scan stays quiet.

## Pull requests and releases

Include the reason for the change, the checks run and any client-visible differences.
The aggregate check is named `CI`. Repository maintainers review changes and coordinate
versions and distribution. This branch builds a wheel and source archive locally.
Merging a pull request does not publish either artifact.
