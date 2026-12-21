"""Exercise the read-only discovery surface without contacting a Permit deployment."""

from __future__ import annotations

from dataclasses import replace
from typing import TYPE_CHECKING

import pytest
from mcp.client import Client

from permit_mcp import TOOL_NAMES, ConfigError, Settings, create_server
from permit_mcp.tools import STANDARD_TOOLS
from tests.support import API_KEY, AR_ID, call_tool, connected, error_text, recorded_requests

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

DISCOVERY_ENV = {
    "PERMIT_API_KEY": API_KEY,
    "PERMIT_MCP_MODE": "discovery",
    "PERMIT_MCP_USER": "operator",
}
DISCOVERY_CALLS = {
    "get_permit_scope": {},
    "list_permit_catalog": {"kind": "projects"},
    "get_permit_object": {"kind": "tenant", "key": "acme"},
    "list_role_assignments": {"user": "alice"},
}


def test_discovery_only_requires_credentials_and_caller() -> None:
    settings = Settings.from_env(DISCOVERY_ENV)
    assert settings == Settings(api_key=API_KEY, mode="discovery", user="operator")
    with pytest.raises(ConfigError, match="PERMIT_API_KEY"):
        Settings.from_env({"PERMIT_MCP_MODE": "discovery"})
    with pytest.raises(ConfigError, match="PERMIT_MCP_USER"):
        create_server(replace(settings, user=None))
    with pytest.raises(ConfigError, match="PERMIT_RESOURCE"):
        Settings.from_env(DISCOVERY_ENV, mode="standard")


@pytest.mark.parametrize("mode", ["read-only", "Discovery", "discovry"])
def test_unknown_mode_never_falls_back_to_write_tools(settings: Settings, mode: str) -> None:
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE"):
        replace(settings, mode=mode)


async def test_discovery_ignores_configured_elements(settings: Settings) -> None:
    assert settings.mode == "standard"
    async with connected(replace(settings, mode="discovery")) as client:
        tools = (await client.list_tools()).tools
        assert client.instructions is not None
        assert "server's credentials" in client.instructions
        assert "check_permission" not in client.instructions
    assert {tool.name for tool in tools} == set(DISCOVERY_CALLS)
    assert all(tool.annotations and tool.annotations.read_only_hint for tool in tools)
    assert not set(DISCOVERY_CALLS).intersection(STANDARD_TOOLS)
    assert (*STANDARD_TOOLS, *DISCOVERY_CALLS) == TOOL_NAMES


async def test_discovery_supports_exclusions() -> None:
    settings = Settings.from_env(DISCOVERY_ENV)
    server = create_server(settings, exclude_tools=["get_permit_scope"])
    async with Client(server) as client:
        tools = (await client.list_tools()).tools
    assert {tool.name for tool in tools} == set(DISCOVERY_CALLS) - {"get_permit_scope"}


@pytest.mark.parametrize("tool", DISCOVERY_CALLS)
async def test_discovery_rejects_unidentified_callers(
    settings: Settings, api: HTTPServer, tool: str
) -> None:
    async def unidentified(_ctx: object) -> str:
        return ""

    result = await call_tool(
        replace(settings, mode="discovery"), tool, DISCOVERY_CALLS[tool], identity=unidentified
    )
    assert "could not be identified" in error_text(result)
    assert not recorded_requests(api)


@pytest.mark.parametrize(
    ("tool", "arguments"),
    [
        ("list_permit_catalog", {"kind": "unknown"}),
        ("list_permit_catalog", {"kind": "roles", "page": 0}),
        ("list_permit_catalog", {"kind": "tenants", "per_page": 101}),
        ("list_permit_catalog", {"kind": "resources", "environment": " "}),
        ("get_permit_object", {"kind": "user", "key": ""}),
        ("get_permit_object", {"kind": "tenant", "key": "acme", "project": ""}),
        ("list_role_assignments", {"user": " "}),
        ("list_role_assignments", {"role": ""}),
        ("list_role_assignments", {"user": "alice", "actor": "bob"}),
        ("get_permit_scope", {"user": "alice"}),
        ("approve_access_request", {"access_request_id": AR_ID}),
    ],
)
async def test_bad_discovery_calls_fail_before_contacting_permit(
    settings: Settings, api: HTTPServer, tool: str, arguments: dict[str, object]
) -> None:
    result = await call_tool(replace(settings, mode="discovery"), tool, arguments)
    error_text(result)
    assert not recorded_requests(api)
