"""Verify that one mismatched row rejects a filtered page at the MCP boundary."""

from __future__ import annotations

from typing import TYPE_CHECKING

import pytest

from permit_mcp import Settings
from tests.support import (
    API_KEY,
    RESOURCE_ID,
    SCOPE_PATH,
    TENANT_ID,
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

SCOPE = {
    "organization_id": "23cf2cb3-2503-49b4-9c93-2e52c4366767",
    "project_id": "90b0c3b8-72ea-40de-9715-c716bdd9e75f",
    "environment_id": "1522afc6-c19f-4d1e-8588-0318921c1e23",
}
FACTS = f"/v2/facts/{SCOPE['project_id']}/{SCOPE['environment_id']}"
SCOPE_CALL = Call("GET", SCOPE_PATH)
PAGE = {"page": "1", "per_page": "30"}
GRANTS = "list_role_assignments"
CATALOG = "list_permit_catalog"
INSTANCES = {"kind": "resource_instances"}
ROW = {
    **SCOPE,
    "id": "588caa82-79b2-4816-99d3-de20bc24c14e",
    "tenant": "shop",
    "tenant_id": TENANT_ID,
}
GRANT = {
    **ROW,
    "user": "carol",
    "user_id": "74d107f0-a40f-4d9c-a158-72865d57261d",
    "role": "owner",
    "role_id": "f893d558-6ad5-40c5-8ec2-eb259ae000dd",
    "resource_instance": "doc:contract",
}
INSTANCE = {**ROW, "resource": "doc", "resource_id": RESOURCE_ID, "key": "contract"}


@pytest.fixture
def discovery(api: HTTPServer) -> Settings:
    api.clear()
    serve_json(api, SCOPE_CALL, SCOPE)
    return Settings(mode="discovery", api_key=API_KEY, api_url=base_url(api))


@pytest.mark.parametrize(
    ("collection", "field"),
    [
        ("role_assignments", "user"),
        ("role_assignments", "role"),
        ("role_assignments", "tenant"),
        ("resource_instances", "tenant"),
        ("resource_instances", "resource"),
    ],
)
@pytest.mark.parametrize("by_id", [False, True])
async def test_every_filtered_row_must_match(
    discovery: Settings, api: HTTPServer, collection: str, field: str, *, by_id: bool
) -> None:
    if collection == "role_assignments":
        tool, args, row = GRANTS, {}, GRANT
    else:
        tool, args, row = CATALOG, INSTANCES, INSTANCE
    selected = row[f"{field}_id"].replace("-", "").upper() if by_id else row[field]
    call = Call("GET", f"{FACTS}/{collection}", {**PAGE, field: selected})
    other = {**row, field: "private", f"{field}_id": ROW["id"]}
    serve_json(api, call, [row, other])
    message = error_text(await call_tool(discovery, tool, {**args, field: selected}))
    assert "private" not in message
    assert [to_call(request) for request in recorded_requests(api)] == [SCOPE_CALL, call]


@pytest.mark.parametrize(
    ("collection", "filters", "row"),
    [
        (
            "role_assignments",
            {"user": "carol ops+team?#", "role": "owner", "tenant": TENANT_ID},
            {**GRANT, "user": "carol ops+team?#"},
        ),
        (
            "role_assignments",
            {"user": GRANT["user_id"].upper(), "role": GRANT["role_id"].replace("-", "")},
            GRANT,
        ),
        (
            "resource_instances",
            {"tenant": "a/b&foo=%", "resource": RESOURCE_ID},
            {**INSTANCE, "tenant": "a/b&foo=%"},
        ),
        (
            "resource_instances",
            {"tenant": TENANT_ID, "resource": "files?#"},
            {**INSTANCE, "resource": "files?#"},
        ),
    ],
)
async def test_filters_accept_encoded_keys_or_matching_ids(
    discovery: Settings,
    api: HTTPServer,
    collection: str,
    filters: dict[str, str],
    row: dict[str, str],
) -> None:
    tool, args = (GRANTS, {}) if collection == "role_assignments" else (CATALOG, INSTANCES)
    call = Call("GET", f"{FACTS}/{collection}", {**PAGE, **filters})
    serve_json(api, call, [row])
    result = payload(await call_tool(discovery, tool, {**args, **filters}))
    assert result["items"] == [{k: v for k, v in row.items() if not k.endswith("_id")}]
    assert [to_call(request) for request in recorded_requests(api)] == [SCOPE_CALL, call]


@pytest.mark.parametrize(
    ("tool", "args"),
    [
        (GRANTS, {"user": "a\nb"}),
        (GRANTS, {"role": "owner\0"}),
        (CATALOG, {**INSTANCES, "tenant": "a\tb"}),
        (CATALOG, {**INSTANCES, "resource": " "}),
        (CATALOG, {"kind": "roles", "resource": "a/b"}),
    ],
)
async def test_invalid_filters_never_reach_permit(
    discovery: Settings, api: HTTPServer, tool: str, args: dict[str, str]
) -> None:
    error_text(await call_tool(discovery, tool, args))
    assert not recorded_requests(api)
