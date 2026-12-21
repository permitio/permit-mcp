"""Mixed mode keeps discovery selections and credentials separate from access workflows."""

from __future__ import annotations

from dataclasses import replace
from typing import TYPE_CHECKING, Any
from uuid import uuid4

import pytest
from mcp.client import Client
from mcp.server.mcpserver import MCPServer

from permit_mcp import TOOL_NAMES, ConfigError, PermitTools, Settings, bound_user, create_server
from permit_mcp._log import REDACTED, scrub
from permit_mcp.tools import DISCOVERY_TOOLS
from tests.support import (
    API_AUTH,
    API_KEY,
    AR_CONFIG_PATH,
    AR_ELEMENT,
    CASES,
    OA_ELEMENT,
    RESOURCE,
    RESOURCE_PATH,
    SCOPE,
    SCOPE_PATH,
    TENANT_PATH,
    USER,
    Call,
    call_tool,
    connected,
    error_text,
    payload,
    recorded_requests,
    serve_case,
    serve_json,
    to_call,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

DISCOVERY_KEY = "test-discovery-credential"
DISCOVERY_AUTH = f"Bearer {DISCOVERY_KEY}"
MIXED_ENV = {
    "PERMIT_MCP_MODE": "mixed",
    "PERMIT_API_KEY": API_KEY,
    "PERMIT_RESOURCE": RESOURCE,
    "PERMIT_ACCESS_REQUEST_ELEMENT": AR_ELEMENT,
    "PERMIT_DISCOVERY_API_KEY": DISCOVERY_KEY,
}
ORG = "76fa7820-47ae-4d16-b705-cd1319eb6ec2"
PROJECT = "b6223abe-25f3-4ef1-b7ce-967a76e180c1"
ENV = "01bb2fc1-9f9e-401a-b92c-42def109d00d"
OTHER_SCOPE = {"organization_id": ORG, "project_id": PROJECT, "environment_id": ENV}


@pytest.mark.parametrize(
    "missing", ["PERMIT_API_KEY", "PERMIT_RESOURCE", "PERMIT_ACCESS_REQUEST_ELEMENT"]
)
def test_mixed_requires_standard_settings(missing: str) -> None:
    with pytest.raises(ConfigError, match=missing):
        Settings.from_env({**MIXED_ENV, missing: ""})


@pytest.mark.parametrize("mode", ["standard", "discovery"])
def test_discovery_key_requires_mixed_mode(mode: str) -> None:
    with pytest.raises(ConfigError, match="PERMIT_DISCOVERY_API_KEY") as caught:
        Settings.from_env(MIXED_ENV, mode=mode)
    assert DISCOVERY_KEY not in str(caught.value)


def test_mixed_keys_are_validated_and_redacted() -> None:
    primary, discovery = uuid4().hex, uuid4().hex
    settings = Settings.from_env(
        {**MIXED_ENV, "PERMIT_API_KEY": primary, "PERMIT_DISCOVERY_API_KEY": discovery}
    )
    assert settings.mode == "mixed"
    assert settings.discovery_api_key == discovery
    for key in (primary, discovery):
        assert key not in repr(settings)
    assert scrub(f"keys {primary} {discovery}") == f"keys {REDACTED} {REDACTED}"
    with pytest.raises(ConfigError, match="PERMIT_DISCOVERY_API_KEY") as caught:
        replace(settings, discovery_api_key=f"{discovery} extra")
    assert primary not in str(caught.value)
    assert discovery not in str(caught.value)


@pytest.mark.parametrize(
    ("access", "approval", "exclude"),
    [
        (AR_ELEMENT, OA_ELEMENT, set()),
        (AR_ELEMENT, OA_ELEMENT, set(DISCOVERY_TOOLS)),
        (AR_ELEMENT, None, {"list_permit_catalog", "create_access_request"}),
        (None, OA_ELEMENT, {"check_permission", "get_permit_scope"}),
    ],
)
async def test_mixed_registers_configured_tools_in_order(
    settings: Settings, access: str | None, approval: str | None, exclude: set[str]
) -> None:
    mixed = replace(
        settings,
        mode="mixed",
        user=USER,
        access_request_element=access,
        operation_approval_element=approval,
    )
    assert len(TOOL_NAMES) == 18
    expected = [
        name
        for name in TOOL_NAMES
        if name not in exclude
        and (access is not None or "access_request" not in name)
        and (approval is not None or "operation_approval" not in name)
    ]
    host: MCPServer[Any] = MCPServer(name="host")
    tools = PermitTools(mixed, bound_user(USER))
    try:
        assert tools.register(host, exclude=exclude) == expected
    finally:
        await tools.aclose()

    async with Client(create_server(mixed, exclude_tools=exclude)) as client:
        assert {tool.name for tool in (await client.list_tools()).tools} == set(expected)
        assert client.instructions is not None
        instructions = client.instructions.lower()
        assert USER in instructions
        assert ("discovery" in instructions) == bool(set(DISCOVERY_TOOLS) - exclude)
        if "discovery" in instructions:
            assert "credentials" in instructions
            assert "recipient" in instructions


async def test_mixed_requires_identity_for_both_families(
    settings: Settings, api: HTTPServer
) -> None:
    mixed = replace(settings, mode="mixed")
    with pytest.raises(ConfigError, match="PERMIT_MCP_USER"):
        create_server(mixed)

    async def unknown(_ctx: object) -> str:
        return ""

    async with connected(mixed, unknown) as client:
        for name in ("get_permit_scope", "list_access_requests"):
            assert "could not be identified" in error_text(await client.call_tool(name, {}))
    assert not recorded_requests(api)


@pytest.mark.parametrize("field", ["project", "environment", "tenant", "resource", "user"])
async def test_discovery_selectors_cannot_override_writes(
    settings: Settings, api: HTTPServer, field: str
) -> None:
    name = "create_access_request"
    args = {**CASES[name].arguments, field: "other"}
    error_text(await call_tool(replace(settings, mode="mixed"), name, args))
    assert not recorded_requests(api)


async def test_mixed_defaults_to_environment_key(settings: Settings, api: HTTPServer) -> None:
    api.clear()
    serve_json(api, Call("GET", SCOPE_PATH), OTHER_SCOPE)
    mixed = replace(settings, mode="mixed")
    async with connected(mixed) as client:
        assert payload(await client.call_tool("get_permit_scope", {})) == OTHER_SCOPE
        error_text(await client.call_tool("list_role_assignments", {"environment": "other"}))
    assert [to_call(r) for r in recorded_requests(api)] == [Call("GET", SCOPE_PATH)] * 2


@pytest.mark.parametrize("project", [None, PROJECT])
@pytest.mark.parametrize("override", [None, API_KEY])
async def test_mixed_primary_key_must_be_environment_scoped(
    settings: Settings, api: HTTPServer, pdp: HTTPServer, project: str | None, override: str | None
) -> None:
    api.clear()
    scope = {"organization_id": ORG, "project_id": project, "environment_id": None}
    serve_json(api, Call("GET", SCOPE_PATH), scope)
    mixed = replace(settings, mode="mixed", discovery_api_key=override)
    async with connected(mixed) as client:
        for tool, args in (
            ("list_permit_catalog", {"kind": "projects"}),
            ("check_permission", CASES["check_permission"].arguments),
        ):
            assert "PERMIT_API_KEY" in error_text(await client.call_tool(tool, args))
    assert [to_call(r) for r in recorded_requests(api)] == [Call("GET", SCOPE_PATH)] * 2
    assert not recorded_requests(pdp)


async def test_discovery_selection_never_changes_actor_or_write_scope(
    settings: Settings, api: HTTPServer, pdp: HTTPServer
) -> None:
    mixed = replace(settings, mode="mixed", discovery_api_key=DISCOVERY_KEY)
    api.clear()
    api.expect_request(SCOPE_PATH, headers={"Authorization": DISCOVERY_AUTH}).respond_with_json(
        {"organization_id": ORG, "project_id": None, "environment_id": None}
    )
    api.expect_request(SCOPE_PATH, headers={"Authorization": API_AUTH}).respond_with_json(SCOPE)
    project = Call("GET", "/v2/projects/other", authorization=DISCOVERY_AUTH)
    environment = Call("GET", f"/v2/projects/{PROJECT}/envs/dev", authorization=DISCOVERY_AUTH)
    filters = {"user": "bob", "tenant": "shop"}
    grants = Call(
        "GET",
        f"/v2/facts/{PROJECT}/{ENV}/role_assignments",
        {"page": "1", "per_page": "30", **filters},
        authorization=DISCOVERY_AUTH,
    )
    serve_json(api, project, {"organization_id": ORG, "id": PROJECT, "key": "other"})
    serve_json(api, environment, {**OTHER_SCOPE, "id": ENV, "key": "dev"})
    serve_json(api, grants, [{**OTHER_SCOPE, **filters, "role": "owner", "id": "grant"}])
    check = CASES["check_permission"]
    write = CASES["create_access_request"]
    serve_case(pdp, check)
    serve_case(api, write)

    async with connected(mixed) as client:
        args = {"project": "other", "environment": "dev", **filters}
        result = payload(await client.call_tool("list_role_assignments", args))
        assert result["items"][0]["user"] == "bob"
        for name, case in (("check_permission", check), ("create_access_request", write)):
            assert payload(await client.call_tool(name, case.arguments)) == case.expected

    assert [to_call(r) for r in recorded_requests(pdp)] == list(check.calls)
    assert [to_call(r) for r in recorded_requests(api)] == [
        Call("GET", SCOPE_PATH, authorization=DISCOVERY_AUTH),
        project,
        environment,
        grants,
        Call("GET", SCOPE_PATH),
        Call("GET", AR_CONFIG_PATH),
        Call("GET", TENANT_PATH),
        Call("GET", RESOURCE_PATH),
        *write.calls,
    ]
