"""Exercise each public MCP tool against an offline Permit HTTP boundary."""

import asyncio
import json
import os
import re
import runpy
from functools import partial
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

import httpx
import pytest
from mcp.server.fastmcp import FastMCP
from mcp.server.fastmcp.exceptions import ToolError
from permit.exceptions import PermitError

from permit_mcp.server import PermitServer


@pytest.fixture
def server(monkeypatch: pytest.MonkeyPatch) -> PermitServer:
    for key, value in {
        "PERMIT_API_KEY": "server-fixture",
        "PERMIT_API_URL": "https://test.invalid/",
        "TENANT": "tenant",
        "RESOURCE_KEY": "docs",
        "PROJECT_ID": "project",
        "ENV_ID": "env",
        "ACCESS_ELEMENTS_CONFIG_ID": "access",
        "OPERATION_ELEMENTS_CONFIG_ID": "operations",
    }.items():
        monkeypatch.setenv(key, value)
    return PermitServer(FastMCP("test"))


def test_mcp_surface(server: PermitServer) -> None:
    tools = asyncio.run(server.mcp.list_tools())
    expected = json.loads(Path(__file__).with_name("tools.json").read_text())
    assert {tool.name: [tool.inputSchema, tool.outputSchema] for tool in tools} == expected
    assert set(expected) == set(CALLS)


def test_exclusions(server: PermitServer) -> None:
    other = PermitServer(FastMCP("filtered"), exclude_tools=["create_access_request"])
    names = {tool.name for tool in asyncio.run(other.mcp.list_tools())}
    assert names == set(CALLS) - {"create_access_request"}
    assert len(asyncio.run(server.mcp.list_tools())) == len(CALLS)


FACTS = "/v2/facts/project/env"
ACCESS = f"{FACTS}/access_requests/access/user/alice/tenant/tenant"
OPERATIONS = "/v2/elements/project/env/config/operations/operation_approval"
USER = {"user_id": "alice"}
REVIEW = {"reviewer_comment": "reviewed"}

CALLS: dict[str, tuple[str, str, dict[str, object]]] = {
    "list_resource_instances": ("GET", f"{FACTS}/resource_instances", {}),
    "list_access_requests": ("GET", ACCESS, {**USER, "resource_instance": 0, "per_page": 2}),
    "create_access_request": ("POST", ACCESS, {**USER, "role": "reader", "reason": "work"}),
    "approve_access_request": (
        "PUT",
        f"{ACCESS}/ar/approve",
        {**USER, "access_request_id": "ar", **REVIEW},
    ),
    "deny_access_request": ("PUT", f"{ACCESS}/ar/deny", {**USER, "access_request_id": "ar"}),
    "list_operation_approvals": ("GET", OPERATIONS, {**USER, "resource_instance": 0}),
    "create_operation_approval": (
        "POST",
        OPERATIONS,
        {**USER, "resource_instance": 0, "reason": "work"},
    ),
    "approve_operation_approval": (
        "PUT",
        f"{OPERATIONS}/op/approve",
        {**USER, "operation_approval_id": "op", **REVIEW},
    ),
    "deny_operation_approval": (
        "PUT",
        f"{OPERATIONS}/op/deny",
        {**USER, "operation_approval_id": "op"},
    ),
}


def _transport(
    monkeypatch: pytest.MonkeyPatch, response: httpx.Response | Exception
) -> list[httpx.Request]:
    requests: list[httpx.Request] = []

    def handle(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        if isinstance(response, Exception):
            raise response
        return response

    client = partial(httpx.AsyncClient, transport=httpx.MockTransport(handle))
    monkeypatch.setattr(httpx, "AsyncClient", client)
    return requests


@pytest.mark.parametrize("name", CALLS)
def test_api_requests(server: PermitServer, monkeypatch: pytest.MonkeyPatch, name: str) -> None:
    method, path, arguments = CALLS[name]
    login = AsyncMock(return_value=SimpleNamespace(element_bearer_token="user-fixture"))
    get_user = AsyncMock(return_value={"name": "Bob"})
    monkeypatch.setattr(server.permit.elements, "login_as", login)
    monkeypatch.setattr(server.permit.api.users, "get_by_id", get_user)
    data = [{"requesting_user_id": "bob"}, {}]
    requests = _transport(monkeypatch, httpx.Response(200, json={"data": data}))
    result = asyncio.run(server.mcp.call_tool(name, arguments))
    (request,) = requests
    assert request.method == method
    assert request.url.host == "test.invalid"
    assert request.url.path == path
    if path.startswith(OPERATIONS):
        login.assert_awaited_once_with("alice", "tenant")
        assert request.headers["Authorization"] == "Bearer user-fixture"
    else:
        login.assert_not_called()
        assert request.headers["Authorization"] == "Bearer server-fixture"

    if method == "PUT":
        assert json.loads(request.content) == (REVIEW if name.startswith("approve") else {})
    elif method == "POST":
        details = {"tenant": "tenant", "resource": "docs"}
        specific = {"role": "reader"} if path == ACCESS else {"resource_instance": 0}
        assert json.loads(request.content) == {
            "access_request_details": {**details, **specific},
            "reason": "work",
        }
    else:
        _assert_list(request, result, get_user)


def _assert_list(request: httpx.Request, result: object, get_user: AsyncMock) -> None:
    expected = {"resource": "docs", "page": "1"}
    if request.url.path == ACCESS:
        expected.update(resource_instance_id="0", per_page="2")
    elif request.url.path == OPERATIONS:
        expected.update(element_id="operations", resource_instance="0", per_page="30")
    else:
        expected.update(tenant="tenant", per_page="100")
    assert dict(request.url.params) == expected
    if request.url.path in {ACCESS, OPERATIONS}:
        get_user.assert_awaited_once_with("bob")
        assert "Bob" in str(result)
    else:
        get_user.assert_not_called()


@pytest.mark.parametrize(
    ("response", "message"),
    [
        (httpx.Response(403, text="private-fixture"), "HTTP 403"),
        (httpx.Response(200, text="private-fixture"), "invalid JSON"),
        (httpx.Response(200, json={"data": ["private-fixture"]}), "Expected a list"),
        (httpx.ConnectError("private-fixture"), "connection"),
    ],
)
def test_redaction(
    server: PermitServer,
    monkeypatch: pytest.MonkeyPatch,
    response: httpx.Response | Exception,
    message: str,
    caplog: pytest.LogCaptureFixture,
) -> None:
    _transport(monkeypatch, response)
    with pytest.raises(ToolError, match=message) as error:
        asyncio.run(server.list_access_requests("alice"))
    assert "private-fixture" not in str(error.value) + caplog.text


@pytest.mark.parametrize("error", [None, PermitError("private-fixture")])
def test_failed_login_sends_no_request(
    server: PermitServer,
    monkeypatch: pytest.MonkeyPatch,
    error: Exception | None,
) -> None:
    login = AsyncMock(return_value=SimpleNamespace(token="wrong-token"), side_effect=error)
    monkeypatch.setattr(server.permit.elements, "login_as", login)
    requests = _transport(monkeypatch, httpx.Response(200))
    with pytest.raises(ToolError, match="Elements login") as caught:
        asyncio.run(server.list_operation_approvals("alice"))
    assert "private-fixture" not in str(caught.value)
    assert not requests


def test_lookups_fail_safely(server: PermitServer, monkeypatch: pytest.MonkeyPatch) -> None:
    lookup = AsyncMock(side_effect=PermitError("private-fixture"))
    monkeypatch.setattr(server.permit.api.users, "get_by_id", lookup)
    _transport(monkeypatch, httpx.Response(200, json={"data": [{"requesting_user_id": "bob"}]}))
    with pytest.raises(ToolError, match="requesting Permit user") as error:
        asyncio.run(server.list_access_requests("alice"))
    assert "private-fixture" not in str(error.value)


@pytest.mark.parametrize("url", ["http://test.invalid", "https://user@test.invalid", ""])
def test_invalid_endpoint(monkeypatch: pytest.MonkeyPatch, url: str) -> None:
    monkeypatch.setenv("PERMIT_API_URL", url)
    with pytest.raises(ToolError, match="PERMIT_API_URL"):
        PermitServer(FastMCP("test"))


def test_required_config(server: PermitServer, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("PROJECT_ID")
    with pytest.raises(ToolError, match="PROJECT_ID"):
        asyncio.run(server.list_resource_instances())


def test_invalid_segment(server: PermitServer) -> None:
    with pytest.raises(ToolError, match="ID or key"):
        asyncio.run(server.approve_access_request("alice", ".."))


def test_module_uses_stdio(server: PermitServer, monkeypatch: pytest.MonkeyPatch) -> None:
    """Starting the installed module must not print protocol-breaking output."""
    transports: list[str] = []

    def run(_self: FastMCP, transport: str) -> None:
        transports.append(transport)

    monkeypatch.setattr(type(server.mcp), "run", run)
    runpy.run_module("permit_mcp", run_name="__main__")
    assert transports == ["stdio"]


def test_openapi_coverage(
    server: PermitServer,
    monkeypatch: pytest.MonkeyPatch,
    tmp_path: Path,
) -> None:
    """Match observed requests to the scoped Permit control-plane snapshot."""
    inventory = json.loads(Path(__file__).with_name("operations.json").read_text())
    login = AsyncMock(return_value=SimpleNamespace(element_bearer_token="user-fixture"))
    monkeypatch.setattr(server.permit.elements, "login_as", login)
    observed = set()
    for name, (_, _, arguments) in CALLS.items():
        with monkeypatch.context() as patch:
            requests = _transport(patch, httpx.Response(200, json={"data": []}))
            asyncio.run(server.mcp.call_tool(name, arguments))
            (request,) = requests
        actual = f"{request.method} {request.url.path}"
        matches = [
            key for key in inventory if re.fullmatch(re.sub(r"\{\w+\}", "[^/]+", key), actual)
        ]
        assert len(matches) == 1, actual
        observed.update(matches)
    expected = {key for key, info in inventory.items() if not info["excluded"]}
    assert observed == expected
    lines = ["## Permit tool coverage", "", "| Stage | Request | Status |", "|---|---|---|"]
    for key, info in inventory.items():
        status = info["excluded"] or "Covered"
        lines.append(f"| {info['stage']} | `{key}` | {status} |")
    summary = Path(os.environ.get("GITHUB_STEP_SUMMARY", tmp_path / "summary.md"))
    with summary.open("a") as stream:
        stream.write("\n".join(lines) + "\n")
