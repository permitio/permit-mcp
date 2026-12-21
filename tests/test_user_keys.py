"""UUID-shaped Permit keys must not silently select someone else's internal user ID."""

from __future__ import annotations

from typing import TYPE_CHECKING
from uuid import UUID

import pytest

from permit_mcp import bound_user
from tests.support import (
    AR_ID,
    CASES,
    FACTS,
    OA_ID,
    SCOPE,
    SCOPE_PATH,
    Call,
    access_requests_path,
    call_tool,
    error_text,
    recorded,
    recorded_requests,
    serve_json,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

    from permit_mcp import Settings

USER_PATH = f"{FACTS}/users"
LOOKUP = Call("GET", f"{USER_PATH}/{AR_ID}")
ALTERNATE = Call("GET", f"{USER_PATH}/{UUID(AR_ID).hex}")
USER_RECORD = {**SCOPE, "id": OA_ID, "key": AR_ID}
PRIVATE = "private profile information"


@pytest.mark.parametrize("tool", ["create_access_request", "create_operation_approval"])
@pytest.mark.parametrize(
    "profile",
    [
        {**USER_RECORD, "id": AR_ID, "key": "another-user"},
        {**USER_RECORD, "environment_id": "other"},
        {**USER_RECORD, "id": None},
        [],
    ],
)
async def test_uuid_requires_an_exact_key_in_this_environment(
    api: HTTPServer, settings: Settings, tool: str, profile: object
) -> None:
    serve_json(api, LOOKUP, profile)
    result = await call_tool(settings, tool, CASES[tool].arguments, bound_user(AR_ID))
    assert "unambiguously" in error_text(result)
    assert [call.path for call in recorded_requests(api)] == [SCOPE_PATH, LOOKUP.path]


@pytest.mark.parametrize("status", [200, 204, 401, 500])
async def test_uuid_collision_or_failed_check_does_not_reach_login(
    api: HTTPServer, settings: Settings, status: int
) -> None:
    serve_json(api, LOOKUP, USER_RECORD)
    serve_json(api, ALTERNATE, {"key": PRIVATE, "id": AR_ID}, status=status)
    result = await call_tool(settings, "list_operation_approvals", {}, bound_user(AR_ID))
    assert "unambiguously" in error_text(result)
    assert PRIVATE not in error_text(result)
    assert all(call.method == "GET" for call in recorded(api))


@pytest.mark.parametrize("same_id", [True, False])
async def test_uuid_key(api: HTTPServer, settings: Settings, *, same_id: bool) -> None:
    serve_json(api, LOOKUP, {**USER_RECORD, "id": AR_ID if same_id else OA_ID})
    serve_json(api, ALTERNATE, {}, status=404)
    listing = Call("GET", access_requests_path(AR_ID))
    serve_json(api, listing, {"data": []})
    result = await call_tool(settings, "list_access_requests", {}, bound_user(AR_ID))
    assert not result.is_error, result.content
    assert recorded(api)[-1].path == listing.path
    assert (ALTERNATE.path in [call.path for call in recorded(api)]) != same_id


@pytest.mark.parametrize("status", [404, 502])
async def test_missing_or_unavailable_lookup_does_not_fall_back_to_internal_ids(
    api: HTTPServer, settings: Settings, status: int
) -> None:
    serve_json(api, LOOKUP, {"detail": PRIVATE}, status=status)
    result = await call_tool(settings, "list_access_requests", {}, bound_user(AR_ID))
    assert "unambiguously" in error_text(result)
    assert PRIVATE not in error_text(result)
    assert [call.path for call in recorded(api)] == [LOOKUP.path]
