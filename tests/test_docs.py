"""The README, the upgrade guide and the changelog match the code.

The README's tools table matches the registered tools, its configuration table matches the
settings `Settings.from_env` reads and their defaults, and every Python block of both documents
type-checks. What CHANGELOG.md says of the tools' output schemas matches the surface snapshot,
which tests/test_surface.py keeps equal to the code.
"""

from __future__ import annotations

import copy
import dataclasses
import json
import re
import subprocess
import sys
import tomllib
from pathlib import Path
from typing import TYPE_CHECKING, Any

import pytest
from mcp.client import Client

from permit_mcp import Settings, create_server
from permit_mcp.config import ENV_VARS
from permit_mcp.tools import STANDARD_TOOLS
from tests.support import CASES, LOGIN_PATH

if TYPE_CHECKING:
    from collections.abc import Callable, Mapping

    from mcp.types import Tool

ROOT = Path(__file__).resolve().parent.parent
README = ROOT / "README.md"
UPGRADE_GUIDE = ROOT / "docs" / "upgrade-to-1.0.md"
CHANGELOG = ROOT / "CHANGELOG.md"
SURFACE_SNAPSHOT = ROOT / "tests" / "snapshots" / "surface.json"
REQUESTER_FIELDS = (
    "requesting_user_email",
    "requesting_user_first_name",
    "requesting_user_last_name",
)
OUTPUT_SCHEMA_CLAIM = (
    "Each tool lists an output schema; list items are Permit's own objects, which carry"
    " `requesting_user_email`, `requesting_user_first_name` and `requesting_user_last_name`."
)
TOOLS_HEADER = "| Tool | Mode | Permit API calls | Description |"
CONFIG_HEADER = "| Variable | Default | Meaning |"
# The settings the README's tool descriptions are shown with.
README_SETTINGS = {"resource": "documents", "tenant": "default"}
SENTENCE_END = re.compile(r"(?<=\.)\s+")
CODE_CELL = re.compile(r"`([^`]+)`")
REQUIRED = "required"
UNSET = "unset"
# Put on the line before a Python block that shows 0.1 code, which no longer type-checks.
SKIP_MARKER = "<!-- docs-check: skip, 0.1 code -->"
PYTHON_BLOCK = re.compile(r"^```python\n(.*?)^```$", re.MULTILINE | re.DOTALL)
# Strict, as for the package. Examples may leave a body as `...`, and the Permit SDK that the
# README's best-practice examples use is not a dependency.
MYPY_CONFIG = """\
[mypy]
python_version = 3.11
strict = True
warn_unreachable = True
disable_error_code = empty-body

[mypy-permit.*]
ignore_missing_imports = True
"""


def table_rows(text: str, header: str) -> list[list[str]]:
    """Return the cells of each row of the table that starts with `header`."""
    lines = text.splitlines()
    assert header in lines, f"README.md has no table with the header {header!r}"
    start = lines.index(header) + 2  # the header and its separator row
    rows: list[list[str]] = []
    for line in lines[start:]:
        if not line.startswith("|"):
            break
        rows.append([cell.strip() for cell in line.strip().strip("|").split("|")])
    return rows


def code_name(cell: str) -> str:
    """Return the name in a cell that holds only a `code` span."""
    match = CODE_CELL.fullmatch(cell)
    assert match is not None, f"expected a cell with one `code` span, found {cell!r}"
    return match.group(1)


def first_sentence(description: str) -> str:
    return SENTENCE_END.split(description, maxsplit=1)[0]


def api_calls(name: str) -> str:
    """Summarize the HTTP exchanges in the wire test, excluding Elements authentication."""
    case = CASES[name]
    calls = []
    for call in case.calls:
        if call.path == LOGIN_PATH:
            continue
        # Permit paths start with /v2/{api}/. The PDP has its own base URL.
        api = "PDP" if case.pdp else call.path.split("/")[2].title()
        calls.append(f"{api} `{call.method}`")
    return " → ".join(calls)


def tool_table_problems(text: str, tools: Mapping[str, Tool]) -> list[str]:
    """Compare each row with MCP discovery and the calls exercised by the wire tests."""
    rows = table_rows(text, TOOLS_HEADER)
    names = [code_name(row[0]) for row in rows]
    if names != list(STANDARD_TOOLS):
        return [f"the tools table lists {names}, expected {list(STANDARD_TOOLS)}"]
    problems = []
    for name, row in zip(names, rows, strict=True):
        tool = tools[name]
        assert tool.annotations is not None
        mode = "Read" if tool.annotations.read_only_hint else "Write"
        expected = [mode, api_calls(name), first_sentence(tool.description or "")]
        if row[1:] != expected:
            problems.append(f"{name}: the README says {row[1:]!r}, expected {expected!r}")
    return problems


def setting_defaults() -> dict[str, object]:
    """Map each environment variable to the default of its Settings field."""
    fields = {field.name: field for field in dataclasses.fields(Settings)}
    return {variable: fields[name].default for name, variable in ENV_VARS.items()}


def default_cell(default: object) -> str:
    """Return the Default cell for a field default: required, unset, or the value as code."""
    if default is dataclasses.MISSING or default == "":
        return REQUIRED
    if default is None:
        return UNSET
    return f"`{default}`"


def config_table_problems(text: str, defaults: Mapping[str, object]) -> list[str]:
    """Compare the configuration table with the variables Settings reads and their defaults."""
    rows = table_rows(text, CONFIG_HEADER)
    variables = [code_name(row[0]) for row in rows]
    problems: list[str] = []
    repeated = sorted({name for name in variables if variables.count(name) > 1})
    if repeated:
        problems.append(f"listed more than once: {repeated}")
    missing = sorted(set(defaults) - set(variables))
    if missing:
        problems.append(f"missing: {missing}")
    extra = sorted(set(variables) - set(defaults))
    if extra:
        problems.append(f"not read by Settings.from_env: {extra}")
    for variable, row in zip(variables, rows, strict=True):
        expected = default_cell(defaults[variable]) if variable in defaults else row[1]
        if row[1] != expected:
            problems.append(
                f"{variable}: the README's default is {row[1]!r}, expected {expected!r}"
            )
    return problems


def output_schema_problems(changelog: str, tools: Mapping[str, Any]) -> list[str]:
    """Check the changelog's output-schema sentence against the snapshot's tools.

    Every tool has an output schema. A list tool (one whose `data` is an array) gives its
    items no schema, since they are Permit's own objects, and its `data` description names
    each requester field.
    """
    problems: list[str] = []
    if OUTPUT_SCHEMA_CLAIM not in " ".join(changelog.split()):
        problems.append(f"CHANGELOG.md does not say: {OUTPUT_SCHEMA_CLAIM}")
    list_tools = 0
    for name, tool in sorted(tools.items()):
        schema = tool.get("output_schema")
        if not schema:
            problems.append(f"{name} lists no output schema")
            continue
        data = schema.get("properties", {}).get("data", {})
        if data.get("type") != "array":
            continue
        list_tools += 1
        if data.get("items") != {}:
            problems.append(f"{name}: its list items have a schema, not Permit's objects as is")
        description = data.get("description", "")
        missing = [field for field in REQUESTER_FIELDS if field not in description]
        if missing:
            problems.append(f"{name}: its data description does not name {', '.join(missing)}")
    if list_tools == 0:
        problems.append("no tool returns a list in data")
    return problems


def snapshot_tools() -> dict[str, Any]:
    tools: dict[str, Any] = json.loads(SURFACE_SNAPSHOT.read_text(encoding="utf-8"))["tools"]
    return tools


def python_blocks(text: str) -> list[str]:
    """Return the code of each Python block in `text`, leaving out those marked as 0.1 code."""
    blocks: list[str] = []
    for match in PYTHON_BLOCK.finditer(text):
        line_before = text[: match.start()].rstrip("\n").rpartition("\n")[2]
        if line_before != SKIP_MARKER:
            blocks.append(match.group(1))
    return blocks


def run_mypy(blocks: Mapping[str, str], directory: Path, cache: Path) -> tuple[int, str]:
    """Type-check each block as a module named by its key; return mypy's status and output."""
    directory.mkdir(parents=True, exist_ok=True)
    config = directory / "mypy.ini"
    config.write_text(MYPY_CONFIG, encoding="utf-8")
    files: list[str] = []
    for name, code in blocks.items():
        path = directory / f"{name}.py"
        path.write_text(code, encoding="utf-8")
        files.append(str(path))
    result = subprocess.run(  # noqa: S603 - this interpreter's mypy on files the test wrote
        [
            sys.executable,
            "-m",
            "mypy",
            "--config-file",
            str(config),
            "--cache-dir",
            str(cache),
            *files,
        ],
        capture_output=True,
        text=True,
        check=False,
        cwd=directory,
    )
    return result.returncode, result.stdout + result.stderr


async def registered_tools() -> dict[str, Tool]:
    settings = Settings(
        api_key="docs-key",
        access_request_element="access-element",
        operation_approval_element="approval-element",
        user="alice",
        **README_SETTINGS,
    )
    async with Client(create_server(settings)) as client:
        tools = (await client.list_tools()).tools
    return {tool.name: tool for tool in tools}


@pytest.fixture
def readme() -> str:
    return README.read_text(encoding="utf-8")


@pytest.fixture(scope="session")
def mypy_cache(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """One mypy cache for the session, so the second run reuses the first one's work."""
    return tmp_path_factory.mktemp("mypy-cache")


async def test_tools_table_matches_the_registered_tools(readme: str) -> None:
    assert tool_table_problems(readme, await registered_tools()) == []


async def test_discovery_table_lists_only_the_operator_tools(readme: str) -> None:
    settings = Settings(api_key="docs-key", mode="discovery", user="operator")
    async with Client(create_server(settings)) as client:
        listed = (await client.list_tools()).tools
    rows = table_rows(readme, "| Tool | What it reads |")
    assert [code_name(row[0]) for row in rows] == [tool.name for tool in listed]


async def test_discovery_examples_cover_the_advertised_inputs(readme: str) -> None:
    settings = Settings(api_key="docs-key", mode="discovery", user="operator")
    async with Client(create_server(settings)) as client:
        schemas = {tool.name: tool.input_schema for tool in (await client.list_tools()).tools}

    examples = table_rows(readme, "| Tool | Example arguments | What to look for |")
    covered: set[tuple[str, str | None]] = set()
    for name, arguments, _ in examples:
        tool = code_name(name)
        schema = schemas[tool]
        args = json.loads(code_name(arguments))
        assert set(schema.get("required", [])) <= args.keys() <= schema["properties"].keys()
        covered.add((tool, args.get("kind")))

    assert covered == {
        (name, kind)
        for name, schema in schemas.items()
        for kind in schema["properties"].get("kind", {}).get("enum", [None])
    }


def test_config_table_matches_the_settings(readme: str) -> None:
    assert config_table_problems(readme, setting_defaults()) == []


def test_documented_python_type_checks(tmp_path: Path, mypy_cache: Path) -> None:
    blocks: dict[str, str] = {}
    for prefix, path in (("readme", README), ("upgrade", UPGRADE_GUIDE)):
        found = python_blocks(path.read_text(encoding="utf-8"))
        assert found, f"no Python block found in {path.name}"
        blocks.update({f"{prefix}_{index}": code for index, code in enumerate(found)})
    status, output = run_mypy(blocks, tmp_path, mypy_cache)
    assert status == 0, output


def _swap_first_two_tool_rows(text: str) -> str:
    lines = text.splitlines()
    first = lines.index(TOOLS_HEADER) + 2
    lines[first], lines[first + 1] = lines[first + 1], lines[first]
    return "\n".join(lines)


def _drop_line(text: str, prefix: str) -> str:
    return "\n".join(line for line in text.splitlines() if not line.startswith(prefix))


TOOL_TABLE_BREAKS: dict[str, Callable[[str], str]] = {
    "wrong-mode": lambda text: text.replace("| Read | PDP", "| Write | PDP"),
    "missing-lookup": lambda text: text.replace("Elements `GET` → Facts `PUT`", "Facts `PUT`"),
    "wrong-api": lambda text: text.replace("| Facts `POST` |", "| Elements `POST` |"),
    "row-missing": lambda text: _drop_line(text, "| `cancel_operation_approval` |"),
    "rows-out-of-order": _swap_first_two_tool_rows,
    "description-changed": lambda text: text.replace(
        "| Deny an access request. |", "| Deny an access request now. |"
    ),
    "unknown-tool": lambda text: text.replace("| `deny_access_request` |", "| `deny_request` |"),
}


@pytest.mark.parametrize("name", sorted(TOOL_TABLE_BREAKS))
async def test_tools_check_fails_when_the_readme_is_wrong(readme: str, name: str) -> None:
    broken = TOOL_TABLE_BREAKS[name](readme)
    assert broken != readme
    assert tool_table_problems(broken, await registered_tools()) != []


async def test_tools_check_fails_when_a_tool_description_changes(readme: str) -> None:
    tools = await registered_tools()
    tools["deny_access_request"] = tools["deny_access_request"].model_copy(
        update={"description": "Reject an access request."}
    )
    assert tool_table_problems(readme, tools) != []


CONFIG_TABLE_BREAKS: dict[str, Callable[[str], str]] = {
    "variable-missing": lambda text: _drop_line(text, "| `PERMIT_PDP_URL` |"),
    "variable-unknown": lambda text: text.replace(
        "| `PERMIT_TENANT` | `default` |",
        "| `PERMIT_TENANT` | `default` |\n| `TENANT` | unset |",
    ),
    "variable-repeated": lambda text: text.replace(
        "| `PERMIT_TENANT` | `default` |",
        "| `PERMIT_TENANT` | `default` | x |\n| `PERMIT_TENANT` | `default` |",
    ),
    "default-changed": lambda text: text.replace(
        "| `PERMIT_TENANT` | `default` |", "| `PERMIT_TENANT` | `main` |"
    ),
    "required-shown-as-unset": lambda text: text.replace(
        "| `PERMIT_RESOURCE` | required |", "| `PERMIT_RESOURCE` | unset |"
    ),
}


@pytest.mark.parametrize("name", sorted(CONFIG_TABLE_BREAKS))
def test_config_check_fails_when_the_readme_is_wrong(readme: str, name: str) -> None:
    broken = CONFIG_TABLE_BREAKS[name](readme)
    assert broken != readme
    assert config_table_problems(broken, setting_defaults()) != []


DEFAULT_CHANGES: dict[str, object] = {
    "PERMIT_TENANT": "main",
    "PERMIT_PDP_URL": "http://localhost:7766",
    "PERMIT_MCP_USER": dataclasses.MISSING,
    "PERMIT_API_KEY": None,
}


@pytest.mark.parametrize("variable", sorted(DEFAULT_CHANGES))
def test_config_check_fails_when_a_default_changes(readme: str, variable: str) -> None:
    defaults = {**setting_defaults(), variable: DEFAULT_CHANGES[variable]}
    assert config_table_problems(readme, defaults) != []


@pytest.mark.parametrize("header", [TOOLS_HEADER, CONFIG_HEADER])
def test_missing_table_fails(readme: str, header: str) -> None:
    with pytest.raises(AssertionError, match="no table"):
        table_rows(readme.replace(header, "| Something | Else |"), header)


def test_first_sentence_ends_at_the_first_full_stop() -> None:
    assert first_sentence("Cancel it (the ID, not the key). Permit refuses.") == (
        "Cancel it (the ID, not the key)."
    )


def test_marked_blocks_are_left_out() -> None:
    text = (
        "```python\nchecked = 1\n```\n\n"
        f"{SKIP_MARKER}\n```python\nold = 1\n```\n\n"
        "```json\n{}\n```\n"
    )
    assert python_blocks(text) == ["checked = 1\n"]


def test_the_upgrade_guide_leaves_out_only_its_0_1_example() -> None:
    text = UPGRADE_GUIDE.read_text(encoding="utf-8")
    blocks = python_blocks(text)
    assert len(blocks) == len(PYTHON_BLOCK.findall(text)) - 1
    assert not any("mcp.server.fastmcp" in block for block in blocks)


def test_type_check_fails_on_a_wrong_block(tmp_path: Path, mypy_cache: Path) -> None:
    wrong = "from permit_mcp import create_server\n\nserver = create_server(exclude=['x'])\n"
    status, output = run_mypy({"wrong": wrong}, tmp_path, mypy_cache)
    assert status != 0
    assert "wrong.py" in output


def test_the_changelog_s_output_schema_sentence_matches_the_snapshot() -> None:
    changelog = CHANGELOG.read_text(encoding="utf-8")
    assert output_schema_problems(changelog, snapshot_tools()) == []


def _items_with_a_schema(tools: dict[str, Any]) -> None:
    tools["list_access_requests"]["output_schema"]["properties"]["data"]["items"] = {
        "properties": {field: {"type": "string"} for field in REQUESTER_FIELDS},
        "type": "object",
    }


def _description_without_a_field(tools: dict[str, Any]) -> None:
    data = tools["list_operation_approvals"]["output_schema"]["properties"]["data"]
    data["description"] = data["description"].replace("requesting_user_last_name", "the name")


def _no_output_schema(tools: dict[str, Any]) -> None:
    del tools["check_permission"]["output_schema"]


def _no_list_tool(tools: dict[str, Any]) -> None:
    for name in ("list_access_requests", "list_operation_approvals"):
        del tools[name]


@pytest.mark.parametrize(
    ("change", "problem"),
    [
        (_items_with_a_schema, "list_access_requests: its list items have a schema"),
        (
            _description_without_a_field,
            (
                "list_operation_approvals: its data description does not name"
                " requesting_user_last_name"
            ),
        ),
        (_no_output_schema, "check_permission lists no output schema"),
        (_no_list_tool, "no tool returns a list in data"),
    ],
)
def test_output_schema_check_fails_when_the_snapshot_differs(
    change: Callable[[dict[str, Any]], None], problem: str
) -> None:
    tools = copy.deepcopy(snapshot_tools())
    change(tools)
    problems = output_schema_problems(CHANGELOG.read_text(encoding="utf-8"), tools)
    assert len(problems) == 1
    assert problems[0].startswith(problem)


def test_output_schema_check_fails_on_the_old_changelog_sentence() -> None:
    old = "Each tool lists an output schema with these fields, so clients can read its structured"
    changelog = CHANGELOG.read_text(encoding="utf-8").replace(
        "Each tool lists an output schema;", f"{old} result. Gone:"
    )
    assert output_schema_problems(changelog, snapshot_tools()) == [
        f"CHANGELOG.md does not say: {OUTPUT_SCHEMA_CLAIM}"
    ]


# The tools the 0.1 server registered, from its src/permit_mcp/server.py.
TOOLS_0_1 = (
    "list_resource_instances",
    "create_access_request",
    "list_access_requests",
    "approve_access_request",
    "deny_access_request",
    "create_operation_approval",
    "list_operation_approvals",
    "approve_operation_approval",
    "deny_operation_approval",
)


def kept_on_purpose() -> str:
    """The 1.0.0 changelog's "Kept on purpose" section."""
    changelog = CHANGELOG.read_text(encoding="utf-8")
    section = changelog.split("### Kept on purpose\n", 1)[1]
    return section.split("\n## ", 1)[0].split("\n### ", 1)[0]


def test_the_kept_tool_names_and_variables_are_the_0_1_ones() -> None:
    kept = kept_on_purpose()
    assert set(TOOLS_0_1) <= set(STANDARD_TOOLS)
    assert "Version 1.0 keeps all nine 0.1 tool names and adds five tools." in kept
    assert len(TOOLS_0_1) == 9
    assert set(STANDARD_TOOLS) - set(TOOLS_0_1) == {
        "check_permission",
        "get_access_request",
        "get_operation_approval",
        "cancel_access_request",
        "cancel_operation_approval",
    }
    assert "`PERMIT_API_KEY` and `PERMIT_PDP_URL` keep their 0.1 names." in kept
    assert {ENV_VARS["api_key"], ENV_VARS["pdp_url"]} == {"PERMIT_API_KEY", "PERMIT_PDP_URL"}


def test_the_upgrade_guide_lists_all_new_tools_for_embedders() -> None:
    guide = UPGRADE_GUIDE.read_text(encoding="utf-8")
    checklist = guide.split("## Embedders", 1)[1].split("\n## ", 1)[0]

    assert set(STANDARD_TOOLS) - set(TOOLS_0_1) <= set(re.findall(r"`(\w+)`", checklist))


def test_the_readme_lists_the_deprecations(readme: str) -> None:
    assert "\n## Deprecations\n\nNone in 1.0." in readme


def test_the_code_of_conduct_names_the_project_s_contact() -> None:
    pyproject = tomllib.loads((ROOT / "pyproject.toml").read_text(encoding="utf-8"))
    (email,) = [author["email"] for author in pyproject["project"]["authors"]]
    conduct = (ROOT / "CODE_OF_CONDUCT.md").read_text(encoding="utf-8")
    assert f"<{email}>" in conduct
