"""Check optional discovery inputs before MCP can silently discard a filter."""

from __future__ import annotations

from importlib.metadata import version
from typing import TYPE_CHECKING

import pytest

from permit_mcp import Settings
from tests.support import (
    API_KEY,
    SCOPE_PATH,
    Call,
    base_url,
    call_tool,
    error_text,
    payload,
    recorded,
    recorded_requests,
    serve_json,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

_PROJECT = "b6223abe-25f3-4ef1-b7ce-967a76e180c1"
_ENV = "01bb2fc1-9f9e-401a-b92c-42def109d00d"
_GRANTS = "list_role_assignments"
_CATALOG = "list_permit_catalog"
_LOOKUP = "get_permit_object"
_PATH = f"/v2/facts/{_PROJECT}/{_ENV}/role_assignments"


@pytest.fixture
def discovery(api: HTTPServer) -> Settings:
    api.clear()
    scope = {
        "organization_id": "76fa7820-47ae-4d16-b705-cd1319eb6ec2",
        "project_id": _PROJECT,
        "environment_id": _ENV,
    }
    serve_json(api, Call("GET", SCOPE_PATH), scope)
    serve_json(api, Call("GET", _PATH), [])
    return Settings(mode="discovery", api_key=API_KEY, api_url=base_url(api))


@pytest.mark.parametrize(
    ("name", "args"),
    [
        (_GRANTS, {"user": "null"}),
        (_GRANTS, {"role": " \tnull\n"}),
        (_GRANTS, {"tenant": "null"}),
        (_GRANTS, {"project": "null"}),
        (_GRANTS, {"environment": "null"}),
        (_CATALOG, {"kind": "resource_instances", "tenant": "null"}),
        (_CATALOG, {"kind": "roles", "resource": "null"}),
        (_CATALOG, {"kind": "resources", "key_contains": "null"}),
        (_LOOKUP, {"kind": "user", "key": "alice", "environment": "null"}),
    ],
)
async def test_ambiguous_null_string_is_rejected_before_scope_lookup(
    discovery: Settings, api: HTTPServer, name: str, args: dict[str, str]
) -> None:
    result = await call_tool(discovery, name, args)
    if version("mcp").startswith("2.3."):
        assert "null" in error_text(result)
        assert recorded_requests(api) == []
    elif name == _GRANTS and args.keys() <= {"user", "tenant"}:
        assert payload(result)["items"] == []
        assert recorded(api) == [Call("GET", _PATH, {"page": "1", "per_page": "30", **args})]
    else:
        error_text(result)


@pytest.mark.parametrize("user", [None, "nullify", "NULL", '"null"'])
async def test_json_null_omits_only_the_specified_filter(
    discovery: Settings, api: HTTPServer, user: str | None
) -> None:
    result = await call_tool(discovery, _GRANTS, {"user": user, "role": "reader"})
    assert payload(result)["items"] == []
    query = {"page": "1", "per_page": "30", "role": "reader"}
    if user is not None:
        query["user"] = user
    assert recorded(api) == [Call("GET", _PATH, query)]
