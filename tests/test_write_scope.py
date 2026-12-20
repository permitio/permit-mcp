"""ID-based writes require a caller-visible, pending record in the configured scope."""

from __future__ import annotations

import socket
from typing import TYPE_CHECKING, Any
from uuid import UUID

import pytest
from werkzeug import Response

from permit_mcp import bound_user
from tests.support import (
    ACCESS_RECORD,
    AR_CONFIG_PATH,
    AR_PATH,
    CASES,
    CHANGE_BY_ID,
    OA_ID,
    PREFLIGHT_RESPONSES,
    READ_ACCESS,
    Call,
    access_requests_path,
    call_tool,
    error_text,
    login_call,
    payload,
    recorded,
    serve_case,
    serve_json,
)

if TYPE_CHECKING:
    from collections.abc import Iterator

    from pytest_httpserver import HTTPServer
    from werkzeug import Request

    from permit_mcp import Settings


@pytest.mark.parametrize("name", CHANGE_BY_ID)
@pytest.mark.parametrize(
    "field",
    ["id", "type", "status", "environment_id", "tenant", "resource", "element_config_id"],
)
async def test_unavailable_request_is_never_changed(
    api: HTTPServer, settings: Settings, name: str, field: str
) -> None:
    case = CASES[name]
    read = case.calls[1]
    record = PREFLIGHT_RESPONSES[read.path]
    invalid: dict[str, Any] = {**record, "reason": "private request"}
    if field in ("tenant", "resource", "element_config_id"):
        invalid["access_request_details"] = {**record["access_request_details"], field: OA_ID}
    elif field == "status":
        invalid[field] = "approved"
    elif field == "type":
        invalid[field] = "operation_approval" if read == READ_ACCESS else "access_request"
    else:
        invalid[field] = "d4be939b-1f4a-4441-a163-1b55793e0963"
    api.expect_oneshot_request(read.path, method="GET").respond_with_json(invalid)
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert "private request" not in error_text(result)
    assert recorded(api) == [login_call(), read]


@pytest.mark.parametrize("name", CHANGE_BY_ID)
async def test_failed_read_never_sends_a_put(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    read = case.calls[1]
    api.expect_oneshot_request(read.path, method="GET").respond_with_json({}, status=404)
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert "404" in error_text(result)
    assert recorded(api) == [login_call(), read]


@pytest.mark.parametrize("name", CHANGE_BY_ID)
@pytest.mark.parametrize(
    "change",
    [
        {"id": "d4be939b-1f4a-4441-a163-1b55793e0963"},
        {"status": "pending"},
        {"project_id": "foreign-project"},
        {"type": "unknown"},
        {"access_request_details": None},
        {"access_request_details": {**ACCESS_RECORD["access_request_details"], "tenant": OA_ID}},
    ],
)
async def test_mismatched_acknowledgement_is_not_reported_as_success(
    api: HTTPServer, settings: Settings, name: str, change: dict[str, object]
) -> None:
    case = CASES[name]
    response = {**case.response, **change, "reason": "private response"}
    serve_case(api, case, response=response)

    result = await call_tool(settings, name, case.arguments)

    message = error_text(result)
    assert "check the request status" in message
    assert "private response" not in message
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("body", ["", "null", "[]", "{}", '{"status":"approved"}'])
async def test_invalid_200_does_not_acknowledge_a_write(
    api: HTTPServer, settings: Settings, body: str
) -> None:
    case = CASES["approve_access_request"]
    api.expect_oneshot_request(case.calls[-1].path, method="PUT").respond_with_data(body)
    serve_case(api, case)

    result = await call_tool(settings, "approve_access_request", case.arguments)

    assert "check the request status" in error_text(result)
    assert recorded(api) == list(case.calls)


async def test_put_is_never_retried_after_a_disconnect(api: HTTPServer, settings: Settings) -> None:
    case = CASES["approve_access_request"]

    def disconnect(request: Request) -> Response:
        # pytest-httpserver logs the PUT after this handler returns. Werkzeug then
        # iterates the body, so the client sees the disconnect only after the log entry.
        def drop_before_first_byte() -> Iterator[bytes]:
            request.environ["werkzeug.socket"].shutdown(socket.SHUT_RDWR)
            yield b""

        return Response(drop_before_first_byte())

    api.expect_oneshot_request(case.calls[-1].path, method="PUT").respond_with_handler(disconnect)
    serve_case(api, case)

    result = await call_tool(settings, "approve_access_request", case.arguments)

    assert "check the request status" in error_text(result)
    assert recorded(api) == list(case.calls)


async def test_requester_cancels_using_their_pending_list(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["cancel_access_request"]
    api.expect_oneshot_request(READ_ACCESS.path, method="GET").respond_with_json({}, status=403)
    serve_case(api, case)
    listing = Call(
        "GET",
        access_requests_path("bob"),
        query={"status": "pending", "page": "1", "per_page": "100"},
    )
    serve_json(api, listing, {"data": [ACCESS_RECORD]})

    result = await call_tool(settings, "cancel_access_request", case.arguments, bound_user("bob"))

    assert payload(result) == case.expected
    assert recorded(api) == [
        login_call("bob"),
        READ_ACCESS,
        listing,
        login_call("bob"),
        case.calls[-1],
    ]


async def test_rebac_requester_can_cancel_from_a_later_page(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["cancel_access_request"]
    api.expect_oneshot_request(READ_ACCESS.path, method="GET").respond_with_json({}, status=403)
    serve_case(api, case)
    others = [{**ACCESS_RECORD, "id": str(UUID(int=i))} for i in range(100)]
    api.expect_oneshot_request(AR_PATH, method="GET").respond_with_json({"data": others})
    api.expect_request(AR_PATH, method="GET").respond_with_json({"data": [ACCESS_RECORD]})

    result = await call_tool(
        settings, "cancel_access_request", {**case.arguments, "resource_instance": "doc"}
    )

    assert payload(result) == case.expected
    assert [call.query for call in recorded(api) if call.path == AR_PATH] == [
        {"status": "pending", "resource_instance_id": "doc", "page": page, "per_page": "100"}
        for page in ("1", "2")
    ]


@pytest.mark.parametrize(
    "page",
    [
        {},
        {"data": []},
        {"data": [{**ACCESS_RECORD, "id": OA_ID}]},
        {"data": [{**ACCESS_RECORD, "status": "denied"}]},
        {"data": [{**ACCESS_RECORD, "environment_id": "other"}]},
        {"data": [ACCESS_RECORD, ACCESS_RECORD]},
    ],
)
async def test_cancel_requires_a_single_scoped_pending_match(
    api: HTTPServer, settings: Settings, page: dict[str, Any]
) -> None:
    case = CASES["cancel_access_request"]
    api.expect_oneshot_request(READ_ACCESS.path, method="GET").respond_with_json({}, status=403)
    api.expect_request(AR_PATH, method="GET").respond_with_json(page)
    serve_case(api, case)

    result = await call_tool(settings, "cancel_access_request", case.arguments)

    error_text(result)
    assert [call.path for call in recorded(api)] == [login_call().path, READ_ACCESS.path, AR_PATH]


async def test_cancel_never_scans_an_unbounded_listing(api: HTTPServer, settings: Settings) -> None:
    case = CASES["cancel_access_request"]
    api.expect_oneshot_request(READ_ACCESS.path, method="GET").respond_with_json({}, status=403)
    others = [{**ACCESS_RECORD, "id": str(UUID(int=i))} for i in range(100)]
    api.expect_request(AR_PATH, method="GET").respond_with_json(
        {"data": others, "page_count": 1_000_000}
    )
    serve_case(api, case)

    result = await call_tool(settings, "cancel_access_request", case.arguments)

    error_text(result)
    assert [call.query["page"] for call in recorded(api) if call.path == AR_PATH] == [
        "1",
        "2",
        "3",
        "4",
        "5",
    ]
    assert not any(call.method == "PUT" for call in recorded(api))


async def test_forbidden_metadata_is_not_a_requester_read_denial(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["cancel_access_request"]
    api.expect_oneshot_request(AR_CONFIG_PATH, method="GET").respond_with_json({}, status=403)
    serve_case(api, case)

    result = await call_tool(settings, "cancel_access_request", case.arguments)

    assert "403" in error_text(result)
    assert recorded(api) == [login_call(), READ_ACCESS]
