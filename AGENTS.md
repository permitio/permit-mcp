# Permit MCP development

- This is the 1.x line. Use a feature branch from `release/v1`, not `main`.
  See [CONTRIBUTING.md](CONTRIBUTING.md) for setup.
- Use `uv sync --locked --all-packages` for the server and example. Keep one workspace lock.
- Run `uv run --locked --all-packages prek run --all-files` and
  `uv run --no-sync pytest -q`. Run `pnpm test` from `.github/scripts` for notification changes.
- Use `uv build --no-sources` to test packaging. Do not publish from a development checkout.
- Test MCP changes at the HTTP boundary. Preserve the stdio protocol and certificate tests.
  Keep snapshots reviewable and explain any changes to the public tool surface.
- Use synthetic credentials. Do not contact live Permit environments or send notifications
  from tests, except by running `tests/e2e` locally with the owner's keys; CI does not run it.
  Pull request jobs must have read-only permissions and no webhook secrets.
