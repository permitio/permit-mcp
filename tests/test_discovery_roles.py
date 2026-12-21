"""Resource selectors must identify the same resource in both role collections."""

from __future__ import annotations

from typing import TYPE_CHECKING

import pytest

from permit_mcp import Settings
from tests.support import (
    API_KEY,
    RESOURCE_ID,
    SCOPE_PATH,
    Call,
    base_url,
    call_tool,
    error_text,
    payload,
    recorded_requests,
    serve_json,
    to_call,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

PROJECT = "b6223abe-25f3-4ef1-b7ce-967a76e180c1"
ENV = "01bb2fc1-9f9e-401a-b92c-42def109d00d"
SCOPE = {
    "organization_id": "76fa7820-47ae-4d16-b705-cd1319eb6ec2",
    "project_id": PROJECT,
    "environment_id": ENV,
}
SCHEMA = f"/v2/schema/{PROJECT}/{ENV}"
SCOPE_CALL = Call("GET", SCOPE_PATH)
PAGE = {"page": "1", "per_page": "30"}
ROLES = Call("GET", f"{SCHEMA}/roles", PAGE)
ROLE = {**SCOPE, "key": "viewer", "name": "Viewer", "id": "dff6de20-aabb-4f0a-bbec-f6ced8c25e18"}
CATALOG = "list_permit_catalog"


@pytest.fixture
def discovery(api: HTTPServer) -> Settings:
    api.clear()
    serve_json(api, SCOPE_CALL, SCOPE)
    return Settings(mode="discovery", api_key=API_KEY, api_url=base_url(api))


@pytest.mark.parametrize(
    ("selector", "key"),
    [(RESOURCE_ID, "invoice"), (RESOURCE_ID.replace("-", "").upper(), "invoice"), (ENV, ENV)],
)
async def test_uuid_resource_filter_uses_resolved_key_for_both_role_sources(
    discovery: Settings, api: HTTPServer, selector: str, key: str
) -> None:
    lookup = Call("GET", f"{SCHEMA}/resources/{selector}")
    resource_roles = Call("GET", f"{SCHEMA}/resources/{key}/roles", PAGE)
    serve_json(api, lookup, {**SCOPE, "id": RESOURCE_ID, "key": key})
    serve_json(api, ROLES, [{**ROLE, "permissions": [f"{key}:read", "other:write"]}])
    serve_json(
        api,
        resource_roles,
        [{**ROLE, "resource": key, "resource_id": RESOURCE_ID, "permissions": ["view"]}],
    )

    result = await call_tool(discovery, CATALOG, {"kind": "roles", "resource": selector})
    assert [(r["scope"], r["permissions"]) for r in payload(result)["items"]] == [
        ("top-level", [f"{key}:read"]),
        (key, ["view"]),
    ]
    assert [to_call(req) for req in recorded_requests(api)] == [
        SCOPE_CALL,
        lookup,
        ROLES,
        resource_roles,
    ]


@pytest.mark.parametrize(
    "change",
    [
        {"id": PROJECT},
        {"id": "invalid", "key": RESOURCE_ID},
        {"organization_id": ENV},
        {"project_id": ENV},
        {"environment_id": PROJECT},
        {"key": None},
        {"key": "../other"},
        {"key": API_KEY},
    ],
)
async def test_invalid_resource_resolution_stops_before_reading_roles(
    discovery: Settings, api: HTTPServer, change: dict[str, str | None]
) -> None:
    lookup = Call("GET", f"{SCHEMA}/resources/{RESOURCE_ID}")
    serve_json(api, lookup, {**SCOPE, "id": RESOURCE_ID, "key": "invoice", **change})
    result = await call_tool(discovery, CATALOG, {"kind": "roles", "resource": RESOURCE_ID})
    assert API_KEY not in error_text(result)
    assert [to_call(req) for req in recorded_requests(api)] == [SCOPE_CALL, lookup]


@pytest.mark.parametrize("fields", [{}, {"resource": "other"}])
async def test_resource_role_must_identify_the_requested_resource(
    discovery: Settings, api: HTTPServer, fields: dict[str, str]
) -> None:
    resource_roles = Call("GET", f"{SCHEMA}/resources/invoice/roles", PAGE)
    serve_json(api, ROLES, [])
    serve_json(api, resource_roles, [{**ROLE, **fields, "name": "private"}])
    result = await call_tool(discovery, CATALOG, {"kind": "roles", "resource": "invoice"})
    assert "private" not in error_text(result)
    assert [to_call(req) for req in recorded_requests(api)] == [SCOPE_CALL, ROLES, resource_roles]
