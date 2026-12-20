#!/usr/bin/env bash
set -euo pipefail

# Separate an incomplete scan (2) from findings (1).
trap 'echo "::error::Dependency scan did not complete"; exit 2' ERR
work=$(mktemp -d)
mkdir -p "$work/trees"/{floor,ceiling,workspace}
cp uv.lock .github/scripts/pnpm-lock.yaml "$work/trees/workspace"
minimum=$(uv run --no-project --python 3.13 python -c '
import tomllib
with open("pyproject.toml", "rb") as manifest:
    print(tomllib.load(manifest)["project"]["requires-python"].removeprefix(">="))
')
uv pip compile pyproject.toml --resolution lowest-direct --python-version "$minimum" \
  --exclude-newer "7 days" -o "$work/trees/floor/requirements.txt" --quiet
uv pip compile pyproject.toml --resolution highest --python-version "$(cat .python-version)" \
  --exclude-newer "7 days" -o "$work/trees/ceiling/requirements.txt" --quiet
trivy fs --scanners vuln --include-dev-deps --ignore-unfixed --severity HIGH,CRITICAL \
  --format json --output "$work/report.json" "$work/trees"
bash .github/scripts/check-audit.sh "$work/report.json" || exit "$?"
