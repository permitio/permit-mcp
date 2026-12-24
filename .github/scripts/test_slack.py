"""Tests for the steps that post to Slack, in ci.yml and security.yml.

The action permitio/actions/slack-notify builds the messages and has its own tests. These
check what actionlint does not read: that each config names only what its job can read, that a
webhook reaches only the two steps that post, and what the last step posts when the action
did not start.

Run with:
uv run --only-dev pytest -c .github/scripts/pytest.ini .github/scripts/test_slack.py
"""

from __future__ import annotations

import json
import os
import re
import subprocess
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any

import pytest

from format_audit import render_check_report
from harness import WORKFLOWS, read_workflow, stand_in, tool

if TYPE_CHECKING:
    from pathlib import Path

RND = "PERMITIO_RND_SLACK_WEBHOOK_URL"
SECURITY = "PERMITIO_SECURITY_ALERTS_SLACK_WEBHOOK_URL"
WEBHOOK = "https://hooks.slack.com/services/T000/B000/planted"
# Each job that posts: its webhook, and what its last step posts, but for the link.
POSTS = {
    ("ci.yml", "notify"): (
        RND,
        (
            ":warning: permitio/permit-mcp: CI on release/v1 ended with cancelled. "
            "The message with the details was not posted."
        ),
    ),
    ("security.yml", "notify"): (
        SECURITY,
        ":rotating_light: permitio/permit-mcp: the security checks of release/v1 have no report.",
    ),
}
LINK = " <https://github.com/permitio/permit-mcp/actions/runs/42|View the run>"


@dataclass(frozen=True, kw_only=True)
class Post:
    """A job that posts to Slack: the step that runs the action, and the last step."""

    workflow: dict[str, Any]
    job: dict[str, Any]
    action: dict[str, Any]
    last: dict[str, Any]

    @property
    def config(self) -> dict[str, Any]:
        config: dict[str, Any] = json.loads(self.action["with"]["config"])
        return config


def read_posts() -> dict[tuple[str, str], Post]:
    posts = {}
    for path in sorted(WORKFLOWS.glob("*.yml")):
        workflow = read_workflow(path.name)
        for name, job in workflow["jobs"].items():
            for step in job.get("steps", []):
                if step.get("uses", "").startswith("permitio/actions/slack-notify@"):
                    assert (path.name, name) not in posts, f"{name} posts more than once"
                    posts[path.name, name] = Post(
                        workflow=workflow, job=job, action=step, last=job["steps"][-1]
                    )
    return posts


@pytest.fixture(scope="module")
def posts() -> dict[tuple[str, str], Post]:
    return read_posts()


def test_these_jobs_post_and_a_webhook_reaches_only_the_two_steps_that_post(
    posts: dict[tuple[str, str], Post],
) -> None:
    assert list(posts) == list(POSTS)
    for name, post in posts.items():
        webhook = f"${{{{ secrets.{POSTS[name][0]} }}}}"
        assert post.action["with"]["webhook-url"] == webhook
        assert post.last["env"]["WEBHOOK"] == webhook
        assert len(re.findall(r"secrets\.\w*WEBHOOK", json.dumps(post.workflow))) == 2, name


@pytest.mark.parametrize("name", list(POSTS), ids=[file for file, _ in POSTS])
def test_each_config_names_only_what_its_job_can_read(
    posts: dict[tuple[str, str], Post], name: tuple[str, str]
) -> None:
    post = posts[name]
    parts = post.config["parts"]
    needs = post.job["needs"]
    steps = [step["id"] for step in post.job["steps"] if "id" in step]
    assert [part["job"] for part in parts if "job" in part] == post.config.get("jobs", needs)
    assert {part["step"] for part in parts if "step" in part} <= set(steps)
    for kind, source, output in re.findall(
        r"\{(needs|steps)\.([\w-]+)\.(?:outputs\.)?([\w-]+)\}", json.dumps(parts)
    ):
        if kind == "needs":
            assert source in needs
            assert output in post.workflow["jobs"][source]["outputs"]
        else:
            assert source in steps
    assert "dry-run" not in post.action["with"], "a dry run posts nothing"


def test_the_ci_message_reads_the_report_that_the_step_before_it_writes(
    posts: dict[tuple[str, str], Post],
) -> None:
    post = posts["ci.yml", "notify"]
    (audit,) = [part for part in post.config["parts"] if part["type"] == "check"]
    written = json.loads(render_check_report([], []))
    assert {count["key"] for count in audit["counts"]} == set(written) - {"result", "lines"}
    (report,) = [step for step in post.job["steps"] if step.get("name") == "Read the audit"]
    path = report["run"].split()[-1].strip('"')
    assert audit["file"] == path.replace("$RUNNER_TEMP", "${{ runner.temp }}")


@pytest.mark.parametrize("name", list(POSTS), ids=[file for file, _ in POSTS])
@pytest.mark.parametrize("curl_status", [0, 22])
def test_the_last_step_posts_when_the_action_did_not_start(
    tmp_path: Path, posts: dict[tuple[str, str], Post], name: tuple[str, str], curl_status: int
) -> None:
    post = posts[name]
    assert post.action["id"] == "post"
    condition = post.last["if"].removeprefix("${{ ").removesuffix(" }}")
    assert condition == "always() && steps.post.outputs.outcome == ''"
    stand_in(
        tmp_path,
        "curl",
        f"""printf '%s\\n' "$*" >{tmp_path}/args
while (($# > 0)); do
  [[ $1 != --config ]] || cat "$2" >{tmp_path}/config
  shift
done
cat >{tmp_path}/body
exit {curl_status}""",
    )
    values = {
        f"secrets.{POSTS[name][0]}": WEBHOOK,
        "github.repository": "permitio/permit-mcp",
        "github.run_id": "42",
        "github.server_url": "https://github.com",
        "needs.ci.result": "cancelled",
    }
    env = {
        key: re.sub(r"\$\{\{ (\S+) \}\}", lambda match: values[match[1]], value)
        for key, value in post.last["env"].items()
    }
    completed = subprocess.run(
        [tool("bash"), "--noprofile", "--norc", "-euo", "pipefail", "-c", post.last["run"]],
        env={"PATH": f"{tmp_path / 'bin'}{os.pathsep}{os.environ['PATH']}", **env},
        capture_output=True,
        text=True,
        check=False,
    )
    assert completed.returncode == curl_status, completed.stderr
    assert json.loads((tmp_path / "body").read_text()) == {"text": POSTS[name][1] + LINK}
    assert (tmp_path / "config").read_text() == f'url = "{WEBHOOK}"\n'
    args = (tmp_path / "args").read_text()
    assert "--fail " in args
    assert WEBHOOK not in args, "a process list shows the arguments"
