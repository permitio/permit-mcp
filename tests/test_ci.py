"""Check the aggregate gate, scanner reports and fallback without contacting GitHub or Slack."""

import json
import os
import subprocess
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).parents[1]
JOBS = yaml.safe_load((ROOT / ".github/workflows/ci.yml").read_text())["jobs"]


def test_expected_jobs() -> None:
    assert set(JOBS["ci"]["needs"]) == set(JOBS) - {"ci", "notify", "main-failure"}
    for name in ("notify", "main-failure"):
        assert "refs/heads/main" in JOBS[name]["if"]
        assert "pull_request" not in JOBS[name]["if"]
    for job in JOBS.values():
        assert job["timeout-minutes"] <= 15
        for step in job["steps"]:
            action = step.get("uses", "")
            if action:
                assert len(action.split("@")[1]) == 40
            if action.startswith("actions/checkout@"):
                assert step["with"]["persist-credentials"] is False


@pytest.mark.parametrize("result", ["success", "failure", "skipped", "cancelled", ""])
def test_aggregate(result: str) -> None:
    job = JOBS["ci"]
    results = {key: {"result": "success"} for key in job["needs"]}
    if result:
        results["tests"]["result"] = result
    else:
        results.clear()
    run = subprocess.run(
        ["bash", "-c", job["steps"][0]["run"]],
        env={"PATH": os.environ["PATH"], "RESULTS": json.dumps(results)},
        check=False,
        capture_output=True,
    )
    assert (run.returncode == 0) == (result == "success")


@pytest.mark.parametrize(
    ("case", "expected"),
    [
        ("missing", 2),
        ("malformed", 2),
        ("empty", 2),
        ("incomplete", 2),
        ("invalid-finding", 2),
        ("high", 1),
        ("clean", 0),
    ],
)
def test_scan_reports(tmp_path: Path, case: str, expected: int) -> None:
    targets = [
        "floor/requirements.txt",
        "ceiling/requirements.txt",
        "workspace/uv.lock",
        "workspace/pnpm-lock.yaml",
    ]
    report = tmp_path / "report.json"
    results: list[dict[str, object]] = [{"Target": target} for target in targets]
    if case == "empty":
        results.clear()
    elif case == "incomplete":
        results.pop()
    elif case == "high":
        results[0]["Vulnerabilities"] = [
            {"Severity": "HIGH", "VulnerabilityID": "CVE-test", "PkgName": "private-fixture::test"},
        ]
    elif case == "invalid-finding":
        results[0]["Vulnerabilities"] = ["private-fixture"]
    if case != "missing":
        report.write_text("{" if case == "malformed" else json.dumps({"Results": results}))
    run = subprocess.run(
        ["bash", ".github/scripts/check-audit.sh", str(report)],
        cwd=ROOT,
        check=False,
        capture_output=True,
        env={"PATH": os.environ["PATH"]},
    )
    assert run.returncode == expected
    assert b"private-fixture::" not in run.stdout + run.stderr


def test_notification_fallback(tmp_path: Path) -> None:
    step = JOBS["notify"]["steps"][-1]
    # Intercept the final transport. Use no runner secrets or inherited credentials.
    stub = tmp_path / "curl"
    stub.write_text("#!/usr/bin/env bash\nset -euo pipefail\nexit 0\n")
    stub.chmod(0o700)
    env = {
        "PATH": f"{tmp_path}:{os.environ['PATH']}",
        "GITHUB_REPOSITORY": "permitio/permit-mcp",
        "GITHUB_EVENT_NAME": "schedule",
        "RUNNER_TEMP": str(tmp_path),
        "GITHUB_SERVER_URL": "https://github.com",
        "GITHUB_RUN_ID": "42",
        "TITLE": "Test",
        "DETAIL": "<test>",
        "SECRET_NAME": "TEST",
        "WEBHOOK": "https://hooks.slack.com/services/test/only/fixture",
    }
    subprocess.run(["bash", "-c", step["run"]], env=env, check=True, capture_output=True)
    payload = json.loads((tmp_path / "slack-run-failed.json").read_text())
    assert "&lt;test&gt;" in str(payload)
    assert "/actions/runs/42" in str(payload)
    assert env["WEBHOOK"] not in str(payload)
