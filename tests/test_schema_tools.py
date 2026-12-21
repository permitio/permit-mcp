"""Drive the read-only catalog through MCP and verify the exact HTTP exchanges."""

from __future__ import annotations

import asyncio
from typing import TYPE_CHECKING, Any

import pytest

from permit_mcp import Settings
from tests.support import (
    API_KEY,
    SCOPE_PATH,
    Call,
    base_url,
    call_tool,
    connected,
    error_text,
    payload,
    recorded_requests,
    serve_json,
    to_call,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

ORG = "76fa7820-47ae-4d16-b705-cd1319eb6ec2"
PROJECT = "b6223abe-25f3-4ef1-b7ce-967a76e180c1"
ENV = "01bb2fc1-9f9e-401a-b92c-42def109d00d"
ITEM = "dff6de20-aabb-4f0a-bbec-f6ced8c25e18"
SCOPE = {"organization_id": ORG, "project_id": PROJECT, "environment_id": ENV}
ORG_SCOPE = {**SCOPE, "project_id": None, "environment_id": None}
PROJ_SCOPE = {**SCOPE, "environment_id": None}
ROW = {**SCOPE, "id": ITEM, "key": "invoice", "name": "Invoice"}
SCOPE_CALL = Call("GET", SCOPE_PATH)
CATALOG = "list_permit_catalog"
LOOKUP = "get_permit_object"
GRANTS = "list_role_assignments"
PAGE = {"page": "1", "per_page": "30"}
FACTS = f"/v2/facts/{PROJECT}/{ENV}"
SCHEMA = f"/v2/schema/{PROJECT}/{ENV}"


@pytest.fixture
def discovery(api: HTTPServer) -> Settings:
    set_scope(api, SCOPE)
    return Settings(mode="discovery", api_key=API_KEY, api_url=base_url(api))


def set_scope(api: HTTPServer, scope: object) -> None:
    api.clear()
    serve_json(api, SCOPE_CALL, scope)


def calls(api: HTTPServer) -> list[Call]:
    return [to_call(request) for request in recorded_requests(api)]


@pytest.mark.parametrize("scope", [SCOPE, PROJ_SCOPE, ORG_SCOPE])
async def test_scope_excludes_credentials(
    discovery: Settings, api: HTTPServer, scope: dict[str, str | None]
) -> None:
    set_scope(api, {**scope, "token": "sensitive"})
    assert payload(await call_tool(discovery, "get_permit_scope", {})) == scope
    assert calls(api) == [SCOPE_CALL]


@pytest.mark.parametrize(
    "scope",
    [
        None,
        {},
        {"organization_id": ORG},
        {**SCOPE, "project_id": None},
        {**SCOPE, "environment_id": ""},
        {**SCOPE, "organization_id": []},
    ],
)
async def test_missing_or_malformed_scope_never_broadens_a_read(
    discovery: Settings, api: HTTPServer, scope: object
) -> None:
    set_scope(api, scope)
    error_text(await call_tool(discovery, CATALOG, {"kind": "projects"}))
    assert calls(api) == [SCOPE_CALL]


@pytest.mark.parametrize(
    ("kind", "path", "identifier"),
    [
        ("projects", f"/v2/projects/{PROJECT}", PROJECT),
        ("environments", f"/v2/projects/{PROJECT}/envs/{ENV}", ENV),
    ],
)
async def test_fixed_hierarchy_never_lists_siblings(
    discovery: Settings, api: HTTPServer, kind: str, path: str, identifier: str
) -> None:
    call = Call("GET", path)
    serve_json(api, call, {**ROW, "id": identifier, "configuration": "private"})
    result = payload(await call_tool(discovery, CATALOG, {"kind": kind}))
    assert result["items"] == [{"key": "invoice", "name": "Invoice", "id": identifier}]
    assert result["may_have_more"] is False
    assert calls(api) == [SCOPE_CALL, call]
    assert payload(await call_tool(discovery, CATALOG, {"kind": kind, "page": 2}))["items"] == []
    assert calls(api) == [SCOPE_CALL, call, SCOPE_CALL]


@pytest.mark.parametrize(
    ("kind", "args", "path"),
    [
        ("projects", {}, "/v2/projects"),
        ("environments", {"project": "other"}, "/v2/projects/other/envs"),
        ("tenants", {"project": "other", "environment": "dev"}, "/v2/facts/other/dev/tenants"),
    ],
)
async def test_organization_key_browses_one_selected_page(
    discovery: Settings, api: HTTPServer, kind: str, args: dict[str, str], path: str
) -> None:
    set_scope(api, ORG_SCOPE)
    call = Call("GET", path, {"page": "2", "per_page": "1"})
    serve_json(api, call, [{**ROW, "attributes": {"internal": True}}])
    result = await call_tool(discovery, CATALOG, {"kind": kind, **args, "page": 2, "per_page": 1})
    assert payload(result) == {
        "items": [{"key": "invoice", "id": ITEM, "name": "Invoice"}],
        "page": 2,
        "per_page": 1,
        "may_have_more": True,
    }
    assert calls(api) == [SCOPE_CALL, call]


async def test_list_resources_filters_the_page_without_hiding_pagination(
    discovery: Settings, api: HTTPServer
) -> None:
    call = Call("GET", f"{SCHEMA}/resources", {"page": "1", "per_page": "2"})
    serve_json(
        api,
        call,
        {
            "data": [
                {**ROW, "key": "order"},
                {**ROW, "actions": {"list": {}, "get": {}}, "roles": {"member": {}}},
            ]
        },
    )
    result = await call_tool(
        discovery,
        CATALOG,
        {
            "kind": "resources",
            "key_contains": "inv",
            "per_page": 2,
        },
    )
    assert payload(result) == {
        "items": [
            {
                "id": ITEM,
                "key": "invoice",
                "name": "Invoice",
                "actions": ["get", "list"],
                "roles": ["member"],
            }
        ],
        "page": 1,
        "per_page": 2,
        "may_have_more": True,
    }
    assert calls(api) == [SCOPE_CALL, call]


async def test_resource_role_filter_includes_direct_and_rebac_permissions(
    discovery: Settings, api: HTTPServer
) -> None:
    set_scope(api, PROJ_SCOPE)
    schema = f"/v2/schema/{PROJECT}/dev"
    tenant = Call("GET", f"{schema}/roles", PAGE)
    resource = Call("GET", f"{schema}/resources/invoice/roles", PAGE)
    serve_json(
        api,
        tenant,
        [
            {**ROW, "permissions": ["invoice:list", "bill:read"]},
            {**ROW, "permissions": ["other:write"]},
        ],
    )
    serve_json(
        api, resource, [{**ROW, "key": "member", "resource": "invoice", "permissions": ["get"]}]
    )
    result = await call_tool(
        discovery,
        CATALOG,
        {
            "kind": "roles",
            "environment": "dev",
            "resource": "invoice",
        },
    )
    assert [(r["scope"], r["permissions"]) for r in payload(result)["items"]] == [
        ("top-level", ["invoice:list"]),
        ("invoice", ["get"]),
    ]
    assert calls(api) == [SCOPE_CALL, tenant, resource]


async def test_two_concurrent_instance_lists_do_not_share_selection(
    discovery: Settings, api: HTTPServer
) -> None:
    set_scope(api, ORG_SCOPE)
    queries = [
        {"project": p, "environment": p, "resource": "doc", "tenant": p} for p in ("dev", "prod")
    ]
    for p in ("dev", "prod"):
        call = Call("GET", f"/v2/facts/{p}/{p}/resource_instances")
        serve_json(api, call, [{**ROW, "tenant": p, "resource": "doc", "attributes": {"x": 1}}])
    async with connected(discovery) as client:
        results = await asyncio.gather(
            *(client.call_tool(CATALOG, {"kind": "resource_instances", **q}) for q in queries)
        )
    assert [payload(r)["items"] for r in results] == [
        [{"id": ITEM, "key": "invoice", "tenant": p, "resource": "doc"}] for p in ("dev", "prod")
    ]
    assert sorted((c for c in calls(api) if c != SCOPE_CALL), key=lambda c: c.path) == [
        Call(
            "GET", f"/v2/facts/{p}/{p}/resource_instances", {**PAGE, "resource": "doc", "tenant": p}
        )
        for p in ("dev", "prod")
    ]


@pytest.mark.parametrize(
    ("kind", "path"),
    [("tenant", f"{FACTS}/tenants"), ("role", f"{SCHEMA}/roles"), ("user", f"{FACTS}/users")],
)
async def test_get_object_has_no_profile_or_attributes(
    discovery: Settings, api: HTTPServer, kind: str, path: str
) -> None:
    call = Call("GET", f"{path}/invoice")
    serve_json(api, call, {**ROW, "email": "private", "attributes": {"token": "private"}})
    result = payload(await call_tool(discovery, LOOKUP, {"kind": kind, "key": "invoice"}))
    assert result["item"]["id"] == ITEM
    assert "private" not in str(result)
    assert calls(api) == [SCOPE_CALL, call]


async def test_role_assignments_encode_target_filters(discovery: Settings, api: HTTPServer) -> None:
    args = {"tenant": "shop", "user": "alice+shop@example.org", "role": "reviewer"}
    call = Call("GET", f"{FACTS}/role_assignments", {**PAGE, **args})
    serve_json(api, call, [{**ROW, **args, "secret": "private"}])
    assert payload(await call_tool(discovery, GRANTS, args))["items"] == [
        {"id": ITEM, **args, "resource_instance": None}
    ]
    assert calls(api) == [SCOPE_CALL, call]


@pytest.mark.parametrize(
    ("name", "args"),
    [
        (CATALOG, {"kind": "projects", "environment": "dev"}),
        (CATALOG, {"kind": "environments", "tenant": "shop"}),
        (CATALOG, {"kind": "tenants", "resource": "a"}),
        (CATALOG, {"kind": "roles", "key_contains": "x"}),
        (CATALOG, {"kind": "credentials"}),
        (CATALOG, {"kind": "tenants", "page": 0}),
        (GRANTS, {"per_page": 101}),
        (GRANTS, {"user": " "}),
        (LOOKUP, {"kind": "user", "key": "../admin"}),
        (LOOKUP, {"kind": "tenant", "key": "%2fhidden"}),
        (CATALOG, {"kind": "resources", "project": "a/b"}),
    ],
)
async def test_bad_arguments_fail_before_transport(
    discovery: Settings, api: HTTPServer, name: str, args: dict[str, Any]
) -> None:
    error_text(await call_tool(discovery, name, args))
    assert calls(api) == []


@pytest.mark.parametrize(
    ("scope", "args"),
    [
        (SCOPE, {"project": "other"}),
        (SCOPE, {"environment": "other"}),
        (PROJ_SCOPE, {}),
        (ORG_SCOPE, {"environment": "dev"}),
        (ORG_SCOPE, {"project": "proj"}),
    ],
)
async def test_scope_conflicts_or_missing_selection_stop_at_scope(
    discovery: Settings, api: HTTPServer, scope: object, args: dict[str, Any]
) -> None:
    set_scope(api, scope)
    error_text(await call_tool(discovery, GRANTS, args))
    assert calls(api) == [SCOPE_CALL]


@pytest.mark.parametrize(
    "change",
    [
        {"organization_id": ITEM},
        {"project_id": ITEM},
        {"environment_id": ITEM},
        {"key": "other"},
    ],
)
async def test_mismatched_object_never_reaches_the_client(
    discovery: Settings, api: HTTPServer, change: dict[str, str]
) -> None:
    serve_json(api, Call("GET", f"{FACTS}/users/invoice"), {**ROW, **change, "name": "private"})
    message = error_text(await call_tool(discovery, LOOKUP, {"kind": "user", "key": "invoice"}))
    assert "private" not in message


async def test_upstream_failure_excludes_body(discovery: Settings, api: HTTPServer) -> None:
    serve_json(api, Call("GET", f"{SCHEMA}/roles"), {"error": "private"}, status=403)
    message = error_text(await call_tool(discovery, CATALOG, {"kind": "roles"}))
    assert "403" in message
    assert "private" not in message


@pytest.mark.parametrize(
    ("kind", "route"),
    [
        ("projects", f"/v2/projects/{PROJECT}"),
        ("environments", f"/v2/projects/{PROJECT}/envs/{ENV}"),
    ],
)
async def test_fixed_hierarchy_rejects_a_sibling(
    discovery: Settings, api: HTTPServer, kind: str, route: str
) -> None:
    serve_json(api, Call("GET", route), ROW)
    result = await call_tool(discovery, CATALOG, {"kind": kind})
    assert "outside" in error_text(result)


async def test_page_larger_than_requested_is_refused(discovery: Settings, api: HTTPServer) -> None:
    serve_json(api, Call("GET", f"{FACTS}/tenants"), [ROW, ROW])
    result = await call_tool(discovery, CATALOG, {"kind": "tenants", "per_page": 1})
    assert "more results" in error_text(result)
