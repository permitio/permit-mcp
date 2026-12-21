"""A mixed discovery page must fail without returning partial results."""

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
    serve_json,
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
FIRST = "dff6de20-aabb-4f0a-bbec-f6ced8c25e18"
SECOND = "60d39a81-a96a-41d1-8749-01f561cc5cb8"
THIRD = "d78ec965-7db4-498b-be6a-8884b9826597"


@pytest.fixture
def discovery(api: HTTPServer) -> Settings:
    api.clear()
    serve_json(api, Call("GET", SCOPE_PATH), SCOPE)
    return Settings(mode="discovery", api_key=API_KEY, api_url=base_url(api))


@pytest.mark.parametrize("change", [{"resource_id": THIRD}, {"permissions": [API_KEY]}])
async def test_bad_resource_role_discards_both_role_sources(
    discovery: Settings, api: HTTPServer, change: dict[str, object]
) -> None:
    resource = {**SCOPE, "id": RESOURCE_ID, "key": "invoice"}
    serve_json(api, Call("GET", f"{SCHEMA}/resources/{RESOURCE_ID}"), resource)
    direct = {**SCOPE, "id": FIRST, "key": "private-owner", "name": "Owner"}
    serve_json(api, Call("GET", f"{SCHEMA}/roles"), [{**direct, "permissions": ["invoice:read"]}])
    role = {**SCOPE, "resource": "invoice", "resource_id": RESOURCE_ID, "permissions": ["read"]}
    serve_json(
        api,
        Call("GET", f"{SCHEMA}/resources/invoice/roles"),
        [
            {**role, "id": SECOND, "key": "private-reader", "name": "Reader"},
            {**role, "id": THIRD, "key": "private-viewer", "name": "Viewer", **change},
        ],
    )
    args = {"kind": "roles", "resource": RESOURCE_ID}
    result = await call_tool(discovery, "list_permit_catalog", args)
    message = error_text(result)
    assert "private-" not in message
    assert API_KEY not in message
    assert result.structured_content is None


async def test_user_filter_cannot_mix_a_uuid_key_with_another_users_id(
    discovery: Settings, api: HTTPServer
) -> None:
    grant = {**SCOPE, "role": "reader", "tenant": "store"}
    selector = "6abef4f3-692e-469a-9f45-7c077c790fad"
    serve_json(
        api,
        Call("GET", f"/v2/facts/{PROJECT}/{ENV}/role_assignments"),
        [
            {**grant, "id": FIRST, "user": selector, "user_id": THIRD},
            {**grant, "id": SECOND, "user": "private-user", "user_id": selector},
        ],
    )
    result = await call_tool(discovery, "list_role_assignments", {"user": selector})
    assert "private-user" not in error_text(result)
    assert result.structured_content is None
