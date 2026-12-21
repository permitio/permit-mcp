"""Every tool, driven through the MCP protocol, against a local mock of the Permit API.

Each case pins the exact requests a tool sends (method, raw path, query, JSON body,
Authorization) and the value the MCP client receives back.
"""

from __future__ import annotations

import asyncio
import socket
from dataclasses import replace
from typing import TYPE_CHECKING, Any

import pytest
from werkzeug import Response

from permit_mcp import bound_user
from permit_mcp.permit_api import PermitApi, PermitApiError
from permit_mcp.tools import STANDARD_TOOLS
from tests.support import (
    ACCESS_RECORD,
    API_KEY,
    APPROVAL_RECORD,
    APPROVE_DENY_TOOLS,
    AR_CONFIG_PATH,
    AR_ELEMENTS_PATH,
    AR_ID,
    AR_PATH,
    BY_ID_TOOLS,
    CASES,
    CHANGE_BY_ID,
    ELEMENT_AUTH,
    ELEMENT_TOKEN,
    ELEMENTS_TOKEN_TOOLS,
    LOGIN_PATH,
    LOGIN_RESPONSE,
    METADATA,
    OA_CONFIG_PATH,
    OA_ID,
    OA_PATH,
    PDP_PATH,
    RBAC_RESOURCE_ID,
    RBAC_RESOURCE_PATH,
    REDIRECT_TOKEN,
    REQUESTER,
    RESOURCE,
    RESOURCE_PATH,
    SCOPE,
    SCOPE_PATH,
    TENANT,
    TENANT_PATH,
    USER,
    Call,
    access_requests_path,
    base_url,
    call_tool,
    connected,
    error_text,
    login_call,
    payload,
    recorded,
    recorded_requests,
    serve_case,
    serve_data,
    serve_json,
    server_of,
    settings_for,
    to_call,
)

if TYPE_CHECKING:
    from pytest_httpserver import HTTPServer

    from permit_mcp import Settings

LIST_TOOLS = ["list_access_requests", "list_operation_approvals"]
GET_TOOLS = ["get_access_request", "get_operation_approval"]
CREATE_TOOLS = ["create_access_request", "create_operation_approval"]


async def test_every_tool_has_a_case(settings: Settings) -> None:
    async with connected(settings) as client:
        registered = {tool.name for tool in (await client.list_tools()).tools}
    assert registered == set(CASES) == set(STANDARD_TOOLS)
    assert len(STANDARD_TOOLS) == len(set(STANDARD_TOOLS)) == 14


@pytest.mark.parametrize("name", sorted(CASES))
async def test_tool_sends_exact_request_and_returns_api_json(
    api: HTTPServer, pdp: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    target, other = (pdp, api) if case.pdp else (api, pdp)
    serve_case(target, case)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == case.expected
    assert recorded(target) == list(case.calls)
    expected = list(case.calls)
    if name in LIST_TOOLS + BY_ID_TOOLS + CREATE_TOOLS:
        path = AR_CONFIG_PATH if "access_request" in name else OA_CONFIG_PATH
        metadata = [Call("GET", route) for route in (path, TENANT_PATH, RESOURCE_PATH)]
        # Resolve the scope after the caller's read or login and before any write.
        if name in CREATE_TOOLS:
            position = len(expected) - 1
        else:
            position = next(i for i, call in enumerate(expected) if call.method == "GET") + 1
        expected[position:position] = metadata
    assert [to_call(r) for r in recorded_requests(target) if r.path != SCOPE_PATH] == expected
    assert other.log == []
    for request in recorded_requests(target):
        if request.get_data():
            assert request.mimetype == "application/json"


@pytest.mark.parametrize("name", sorted(CASES))
async def test_api_error_reports_status_without_the_api_key(
    api: HTTPServer, pdp: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    target = server_of(case, api, pdp)
    serve_case(target, case, status=403, response={"detail": f"key {API_KEY} may not do this"})

    result = await call_tool(settings, name, case.arguments)

    text = error_text(result)
    assert "403" in text
    assert API_KEY not in text
    assert "may not do this" not in text
    assert recorded(target) == list(case.calls)


@pytest.mark.parametrize("name", LIST_TOOLS + GET_TOOLS)
@pytest.mark.parametrize(
    ("status", "reply"),
    [
        (200, '{"reason":"unverified record'),
        (200, '{"reason":"unverified record","reason":"duplicate"}'),
        (403, '{"detail":"unverified record"}'),
        (502, "<html>unverified record</html>"),
    ],
)
async def test_read_errors_never_expose_unverified_records(
    api: HTTPServer, settings: Settings, name: str, status: int, reply: str
) -> None:
    case = CASES[name]
    serve_json(api, login_call(), LOGIN_RESPONSE)
    serve_data(api, case.calls[-1], reply, status=status)

    result = await call_tool(settings, name, case.arguments)

    message = error_text(result)
    assert f"{name.replace('_', ' ')} returned HTTP {status}" in message
    assert "unverified record" not in message
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("name", LIST_TOOLS + GET_TOOLS + CREATE_TOOLS)
@pytest.mark.parametrize(
    "field",
    [
        "tenant",
        "resource",
        "element_config_id",
        "organization_id",
        "project_id",
        "environment_id",
        "type",
    ],
)
async def test_foreign_records_are_never_exposed(
    api: HTTPServer, settings: Settings, name: str, field: str
) -> None:
    case = CASES[name]
    record = case.response["data"][0] if name in LIST_TOOLS else case.response
    foreign = {**record, "reason": "unrelated private request"}
    if field in ("tenant", "resource", "element_config_id"):
        foreign["access_request_details"] = {
            **record["access_request_details"],
            field: "9289fa53-21a6-4874-bd6d-b21b089d47a7",
        }
    else:
        foreign[field] = "foreign"
    response = {"data": [record, foreign], "total_count": 739} if name in LIST_TOOLS else foreign
    serve_case(api, case, response=response)

    result = await call_tool(settings, name, case.arguments)

    message = error_text(result)
    if name in CREATE_TOOLS:
        assert "check the request status" in message
    else:
        assert "request is unavailable in the configured scope" in message
    assert "unrelated private request" not in message
    assert "739" not in message
    assert result.structured_content is None


@pytest.mark.parametrize("name", GET_TOOLS)
@pytest.mark.parametrize(
    "change",
    [
        {"id": "a8ab8078-7261-4867-91c3-80ff591f54d9"},
        {"access_request_details": None},
        {"access_request_details": {}},
        {"status": "unknown"},
    ],
)
async def test_wrong_or_unverifiable_record_is_refused(
    api: HTTPServer, settings: Settings, name: str, change: dict[str, Any]
) -> None:
    case = CASES[name]
    serve_case(api, case, response={**case.response, **change})

    result = await call_tool(settings, name, case.arguments)

    assert "unavailable in the configured scope" in error_text(result)


@pytest.mark.parametrize("name", GET_TOOLS)
@pytest.mark.parametrize("status", [403, 404])
async def test_denied_and_missing_reads_do_not_request_privileged_metadata(
    api: HTTPServer, settings: Settings, name: str, status: int
) -> None:
    case = CASES[name]
    serve_case(api, case, status=status, response={"detail": f"invalid {ELEMENT_TOKEN}"})

    result = await call_tool(settings, name, case.arguments)

    message = error_text(result)
    assert f"{name.replace('_', ' ')} returned HTTP {status}" in message
    assert ELEMENT_TOKEN not in message
    assert not any(r.path in METADATA for r in recorded_requests(api))


@pytest.mark.parametrize("name", ["list_access_requests", "get_access_request"])
async def test_rbac_requests_use_the_tenant_resource(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    config = {**METADATA[AR_CONFIG_PATH], "settings": {"configureType": "RBAC"}}
    api.expect_oneshot_request(AR_CONFIG_PATH, method="GET").respond_with_json(config)
    record = case.response if name in GET_TOOLS else case.response["data"][0]
    details = {**record["access_request_details"], "resource": RBAC_RESOURCE_ID}
    rbac = {**record, "access_request_details": details}
    response = rbac if name in GET_TOOLS else {**case.response, "data": [rbac]}
    serve_case(api, case, response=response)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == ({"access_request": rbac} if name in GET_TOOLS else {"data": [rbac]})
    paths = [r.path for r in recorded_requests(api)]
    assert RBAC_RESOURCE_PATH in paths
    assert RESOURCE_PATH not in paths


@pytest.mark.parametrize("path", [AR_CONFIG_PATH, TENANT_PATH, RESOURCE_PATH])
async def test_failed_scope_check_does_not_echo_privileged_data_or_poison_cache(
    api: HTTPServer, settings: Settings, path: str
) -> None:
    case = CASES["get_access_request"]
    api.expect_oneshot_request(path, method="GET").respond_with_json(
        {"detail": "private metadata"}, status=403
    )
    serve_case(api, case)

    async with connected(settings) as client:
        denied = await client.call_tool("get_access_request", case.arguments)
        successful = await client.call_tool("get_access_request", case.arguments)

    assert "HTTP 403" in error_text(denied)
    assert "private metadata" not in error_text(denied)
    assert payload(successful) == case.expected


@pytest.mark.parametrize(
    "change",
    [
        {"id": "invalid"},
        {"key": "wrong"},
        {"elements_type": "approval_management"},
        {"settings": None},
        {"environment_id": "wrong"},
        {"project_id": "wrong"},
    ],
)
async def test_invalid_element_metadata_fails_closed(
    api: HTTPServer, settings: Settings, change: dict[str, object]
) -> None:
    case = CASES["get_access_request"]
    config = {**METADATA[AR_CONFIG_PATH], **change}
    api.expect_oneshot_request(AR_CONFIG_PATH, method="GET").respond_with_json(config)
    serve_case(api, case)

    result = await call_tool(settings, "get_access_request", case.arguments)

    assert "cannot resolve metadata" in error_text(result)


@pytest.mark.parametrize("name", LIST_TOOLS + GET_TOOLS)
async def test_requests_are_readable_before_the_element_ui_first_loads(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    path = AR_CONFIG_PATH if "access_request" in name else OA_CONFIG_PATH
    config = {**METADATA[path], "is_active": False}
    api.expect_oneshot_request(path, method="GET").respond_with_json(config)
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == case.expected


async def test_scope_metadata_is_shared_but_reads_are_not(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["get_operation_approval"]
    serve_case(api, case)

    async with connected(settings) as client:
        results = await asyncio.gather(
            *(client.call_tool("get_operation_approval", case.arguments) for _ in range(3))
        )

    assert [payload(result) for result in results] == [case.expected] * 3
    paths = [r.path for r in recorded_requests(api)]
    assert [path for path in paths if path in METADATA] == [
        OA_CONFIG_PATH,
        TENANT_PATH,
        RESOURCE_PATH,
    ]
    assert paths.count(LOGIN_PATH) == paths.count(case.calls[-1].path) == 3


@pytest.mark.parametrize("name", ELEMENTS_TOKEN_TOOLS)
async def test_elements_call_logs_in_as_the_bound_user_first(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    serve_case(api, case)

    await call_tool(settings, name, case.arguments)

    login, elements = recorded(api)[:2]
    assert login == Call("POST", LOGIN_PATH, body={"user_id": "alice", "tenant_id": TENANT})
    assert login.authorization == f"Bearer {API_KEY}"
    assert elements.path.startswith(AR_ELEMENTS_PATH if "access_request" in name else OA_PATH)
    assert elements.authorization == f"Bearer {ELEMENT_TOKEN}"
    assert REDIRECT_TOKEN not in elements.authorization


@pytest.mark.parametrize(
    "login_response",
    [
        pytest.param(
            {**LOGIN_RESPONSE, "element_bearer_token": None, "error": "no such user"},
            id="error-field-set",
        ),
        pytest.param(
            {key: value for key, value in LOGIN_RESPONSE.items() if key != "element_bearer_token"},
            id="redirect-token-only",
        ),
        pytest.param(
            {**LOGIN_RESPONSE, "error": "tenant not found", "error_code": 404},
            id="error-with-token",
        ),
        pytest.param({**LOGIN_RESPONSE, "element_bearer_token": "  "}, id="blank"),
        pytest.param({**LOGIN_RESPONSE, "element_bearer_token": "a\rb"}, id="malformed"),
    ],
)
async def test_unusable_login_response_fails_before_the_elements_call(
    api: HTTPServer, settings: Settings, login_response: dict[str, Any]
) -> None:
    case = CASES["list_operation_approvals"]
    serve_json(api, login_call(), login_response)
    serve_json(api, case.calls[-1], case.response)

    result = await call_tool(settings, "list_operation_approvals", case.arguments)

    error_text(result)
    assert recorded(api) == [login_call()]


@pytest.mark.parametrize("status", [200, 401])
async def test_failed_login_never_exposes_bearer_or_redirect_tokens(
    api: HTTPServer, settings: Settings, status: int
) -> None:
    login = {
        "element_bearer_token": "unused-session-token",
        "token": "unused-redirect-token",
        "redirect_url": "https://example.invalid/unused-private-url",
        "error": "denied unused-session-token unused-redirect-token",
    }
    serve_json(api, login_call(), login, status=status)

    result = await call_tool(settings, "list_operation_approvals", {})

    text = error_text(result)
    assert "unused-session-token" not in text
    assert "unused-redirect-token" not in text
    assert "unused-private-url" not in text
    assert "log in to Elements as the acting user" in text
    assert "denied" not in text
    assert recorded(api) == [login_call()]


async def test_malformed_login_json_never_echoes_a_partial_token(
    api: HTTPServer, settings: Settings
) -> None:
    serve_data(api, login_call(), '{"element_bearer_token":"private-session', status=200)

    result = await call_tool(settings, "list_operation_approvals", {})

    text = error_text(result)
    assert "not JSON" in text
    assert "private-session" not in text
    assert recorded(api) == [login_call()]


async def test_login_http_error_fails_before_the_elements_call(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["create_operation_approval"]
    serve_json(api, login_call(), {"detail": f"bad key {API_KEY}"}, status=401)
    serve_json(api, case.calls[-1], case.response)

    result = await call_tool(settings, "create_operation_approval", case.arguments)

    text = error_text(result)
    assert "401" in text
    assert API_KEY not in text
    assert recorded(api) == [login_call()]


@pytest.mark.parametrize("filtered", [True, False], ids=["filters", "no-filters"])
async def test_access_request_list_carries_no_resource(
    api: HTTPServer, settings: Settings, *, filtered: bool
) -> None:
    # The element scopes the access-request listing. For an RBAC element, Permit matches a
    # resource filter against a value it never stores, and lists nothing.
    case = CASES["list_access_requests"]
    serve_case(api, case)

    result = await call_tool(settings, "list_access_requests", case.arguments if filtered else {})

    payload(result)
    listing = recorded(api)[-1]
    assert listing.path == case.calls[-1].path
    assert "resource" not in listing.query
    assert RESOURCE not in listing.query.values()


@pytest.mark.parametrize("filtered", [True, False], ids=["filters", "no-filters"])
async def test_operation_approval_list_is_scoped_to_the_resource(
    api: HTTPServer, settings: Settings, *, filtered: bool
) -> None:
    # Permit's operation-approval listing ignores the element in its path, so without the
    # resource filter it would list the approvals of every resource type.
    case = CASES["list_operation_approvals"]
    serve_case(api, case)

    result = await call_tool(
        settings, "list_operation_approvals", case.arguments if filtered else {}
    )

    payload(result)
    listing = recorded(api)[-1]
    assert listing.path == case.calls[-1].path
    assert listing.query["resource"] == RESOURCE


@pytest.mark.parametrize("name", LIST_TOOLS)
async def test_list_returns_requesters_as_permit_sends_them(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    record = ACCESS_RECORD if "access_request" in name else APPROVAL_RECORD
    items = [
        {**record, **REQUESTER},
        {**record, "id": OA_ID, "status": "approved", "requesting_user_id": "gone"},
        {**record, "id": "bdbda0cf-7e9a-4419-8768-102acea322f8"},
    ]
    serve_case(api, case, response={"data": items})

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == {"data": items}
    assert recorded(api) == list(case.calls)
    assert not [call for call in recorded(api) if "/users" in call.path]


@pytest.mark.parametrize("name", LIST_TOOLS)
@pytest.mark.parametrize("empty", [True, False], ids=["empty", "populated"])
async def test_request_lists_omit_unverified_page_metadata(
    api: HTTPServer, settings: Settings, name: str, *, empty: bool
) -> None:
    case = CASES[name]
    items = [] if empty else case.response["data"]
    listing = {
        "data": items,
        "total_count": 739,
        "page_count": 148,
        "extra": {"reason": "private request from another scope"},
    }
    serve_case(api, case, response=listing)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == {"data": items}
    assert recorded(api) == list(case.calls)


async def test_list_access_requests_omits_unset_filters(
    api: HTTPServer, settings: Settings
) -> None:
    listing = Call("GET", AR_PATH, query={"page": "1", "per_page": "30"})
    serve_json(api, listing, {"data": [], "total_count": 0, "page_count": 0})

    result = await call_tool(settings, "list_access_requests", {})

    assert payload(result) == {"data": []}
    assert recorded(api) == [listing]


async def test_list_operation_approvals_omits_unset_filters(
    api: HTTPServer, settings: Settings
) -> None:
    listing = Call(
        "GET",
        OA_PATH,
        query={"resource": RESOURCE, "page": "1", "per_page": "30"},
        authorization=ELEMENT_AUTH,
    )
    serve_json(api, login_call(), LOGIN_RESPONSE)
    serve_json(api, listing, {"data": [], "total_count": 0, "page_count": 0})

    result = await call_tool(settings, "list_operation_approvals", {})

    assert payload(result) == {"data": []}
    assert recorded(api) == [login_call(), listing]


@pytest.mark.parametrize("name", CREATE_TOOLS)
async def test_unavailable_scope_prevents_creation(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    api.expect_oneshot_request(RESOURCE_PATH, method="GET").respond_with_json(
        {"detail": "private metadata"}, status=403
    )
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert "cannot resolve metadata" in error_text(result)
    assert "private metadata" not in error_text(result)
    assert recorded(api) == list(case.calls[:-1])


@pytest.mark.parametrize("name", CREATE_TOOLS)
@pytest.mark.parametrize("change", [{"id": "invalid"}, {"status": "approved"}])
async def test_creation_requires_a_pending_request_with_a_uuid(
    api: HTTPServer, settings: Settings, name: str, change: dict[str, str]
) -> None:
    case = CASES[name]
    serve_case(api, case, response={**case.response, **change, "reason": "private response"})

    result = await call_tool(settings, name, case.arguments)

    assert "check the request status" in error_text(result)
    assert "private response" not in error_text(result)
    assert result.structured_content is None
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("name", CREATE_TOOLS)
@pytest.mark.parametrize(
    ("status", "body"),
    [
        (204, ""),
        (200, "null"),
        (200, "{}"),
        (200, '{"private response"'),
        (500, "private response"),
        (None, "private response"),
    ],
)
async def test_unconfirmed_creation_never_reports_success_or_retries(
    api: HTTPServer, settings: Settings, name: str, status: int | None, body: str
) -> None:
    case = CASES[name]
    response = Response(body, status=status)
    if status is None:
        # A connection lost partway through a body gives the caller no usable status.
        response.content_length = len(body) + 1
    api.expect_oneshot_request(case.calls[-1].path, method="POST").respond_with_response(response)
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    message = error_text(result)
    assert "check the request status" in message
    assert "private response" not in message
    if status is None:
        assert "HTTP" not in message
    elif status == 500:
        assert "HTTP 500" in message
    assert result.structured_content is None
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("name", CREATE_TOOLS)
async def test_create_without_instance_leaves_it_out_of_the_body(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    arguments = {key: value for key, value in case.arguments.items() if key != "resource_instance"}
    *before, last = case.calls
    body = dict(last.body)
    details = {k: v for k, v in body["access_request_details"].items() if k != "resource_instance"}
    body["access_request_details"] = details
    case = replace(case, arguments=arguments, calls=(*before, replace(last, body=body)))
    if name == "create_access_request":
        config = {**METADATA[AR_CONFIG_PATH], "settings": {"configureType": "RBAC"}}
        api.expect_oneshot_request(AR_CONFIG_PATH, method="GET").respond_with_json(config)
        stored = {**case.response["access_request_details"], "resource": RBAC_RESOURCE_ID}
        record = {**case.response, "access_request_details": stored}
        expected = {"status": "created", "access_request": record}
        case = replace(case, response=record, expected=expected)
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == case.expected
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("name", APPROVE_DENY_TOOLS)
async def test_review_without_comment_sends_an_empty_object(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    arguments = {key: value for key, value in case.arguments.items() if key != "reviewer_comment"}
    *before, last = case.calls
    case = replace(case, arguments=arguments, calls=(*before, replace(last, body={})))
    serve_case(api, case)

    result = await call_tool(settings, name, case.arguments)

    assert payload(result) == case.expected
    assert recorded(api) == list(case.calls)


@pytest.mark.parametrize("name", CHANGE_BY_ID)
async def test_change_with_empty_response_returns_null(
    api: HTTPServer, settings: Settings, name: str
) -> None:
    case = CASES[name]
    serve_case(api, case, status=204)

    result = await call_tool(settings, name, case.arguments)

    record_key = "operation_approval" if "operation_approval" in name else "access_request"
    assert payload(result) == {"status": case.expected["status"], record_key: None}


async def test_path_segments_are_escaped(api: HTTPServer, settings: Settings) -> None:
    user = "carol ops+team?#"
    path = f"{access_requests_path(user)}/{AR_ID}/approve"
    assert "carol%20ops%2Bteam%3F%23" in path
    call = Call("PUT", path, body={})
    case = CASES["approve_access_request"]
    calls = (login_call(user), case.calls[1], call)
    serve_case(api, replace(case, calls=calls), response={"id": AR_ID, "status": "approved"})

    result = await call_tool(
        settings, "approve_access_request", {"access_request_id": AR_ID}, bound_user(user)
    )

    assert payload(result) == {
        "status": "approved",
        "access_request": {"id": AR_ID, "status": "approved"},
    }
    assert recorded(api) == list(calls)


@pytest.mark.parametrize("user", [".", "..", "a/b", "a\\b"])
async def test_user_key_that_would_change_the_path_sends_nothing(
    api: HTTPServer, settings: Settings, user: str
) -> None:
    serve_case(api, CASES["list_access_requests"])

    result = await call_tool(settings, "list_access_requests", {}, bound_user(user))

    assert "request path" in error_text(result)
    assert api.log == []


@pytest.mark.parametrize("tenant", ["..", "a/b", "a\\b"])
@pytest.mark.parametrize("name", ["create_access_request", "approve_access_request"])
async def test_tenant_that_would_change_the_path_sends_nothing(
    api: HTTPServer, settings: Settings, tenant: str, name: str
) -> None:
    case = CASES[name]
    serve_case(api, case)

    result = await call_tool(replace(settings, tenant=tenant), name, case.arguments)

    assert "request path" in error_text(result)
    assert api.log == []


@pytest.mark.parametrize("element", ["..", "a/b", "a\\b"])
@pytest.mark.parametrize(
    "name", sorted(set(CASES) - {"list_resource_instances", "check_permission"})
)
async def test_element_that_would_change_the_path_sends_nothing(
    api: HTTPServer, settings: Settings, element: str, name: str
) -> None:
    case = CASES[name]
    serve_case(api, case)
    broken = replace(settings, access_request_element=element, operation_approval_element=element)

    result = await call_tool(broken, name, case.arguments)

    assert "request path" in error_text(result)
    assert api.log == []


@pytest.mark.parametrize("name", BY_ID_TOOLS)
@pytest.mark.parametrize("bad_id", ["ar-1", "..", "a/b", f"{AR_ID}/../x", ""])
async def test_non_uuid_id_sends_nothing(
    api: HTTPServer, settings: Settings, name: str, bad_id: str
) -> None:
    case = CASES[name]
    serve_case(api, case)
    id_argument = next(key for key in case.arguments if key.endswith("_id"))

    result = await call_tool(settings, name, {**case.arguments, id_argument: bad_id})

    error_text(result)
    assert api.log == []


async def test_ids_are_uuids_in_the_schema(settings: Settings) -> None:
    async with connected(settings) as client:
        tools = {tool.name: tool for tool in (await client.list_tools()).tools}

    for name in BY_ID_TOOLS:
        properties = tools[name].input_schema["properties"]
        id_argument = next(key for key in properties if key.endswith("_id"))
        assert properties[id_argument]["format"] == "uuid", name


async def test_unset_element_fails_before_any_request(api: HTTPServer) -> None:
    permit = PermitApi(settings_for(base_url(api), access_request_element=None))
    try:
        with pytest.raises(PermitApiError, match="PERMIT_ACCESS_REQUEST_ELEMENT is not set"):
            await permit.list_access_requests(
                USER, status=None, role=None, resource_instance=None, page=1, per_page=30
            )
    finally:
        await permit.aclose()

    assert api.log == []


async def test_key_scope_is_looked_up_once_per_server(api: HTTPServer, settings: Settings) -> None:
    case = CASES["list_resource_instances"]
    serve_case(api, case)

    async with connected(settings) as client:
        first = await client.call_tool("list_resource_instances", case.arguments)
        second = await client.call_tool("list_resource_instances", case.arguments)

    assert payload(first) == payload(second) == case.expected
    scope_lookups = [r for r in recorded_requests(api) if r.path == SCOPE_PATH]
    assert len(scope_lookups) == 1
    assert scope_lookups[0].method == "GET"
    assert scope_lookups[0].headers.get("Authorization") == f"Bearer {API_KEY}"


@pytest.mark.parametrize(
    ("scope", "level"),
    [
        ({"organization_id": "org", "project_id": "proj-id", "environment_id": None}, "project"),
        ({"organization_id": "org", "project_id": None, "environment_id": None}, "organization"),
    ],
)
async def test_key_without_an_environment_is_rejected(
    api: HTTPServer, settings: Settings, scope: dict[str, Any], level: str
) -> None:
    api.clear()
    api.expect_request(SCOPE_PATH, method="GET").respond_with_json(scope)

    result = await call_tool(settings, "list_resource_instances", {})

    text = error_text(result)
    assert f"{level}-level API key" in text
    assert "needs an environment-level API key" in text
    assert recorded(api) == []


async def test_malformed_scope_does_not_poison_the_cache(
    api: HTTPServer, settings: Settings
) -> None:
    api.clear()
    api.expect_oneshot_request(SCOPE_PATH, method="GET").respond_with_json(
        {**SCOPE, "environment_id": "private/environment"}
    )
    api.expect_request(SCOPE_PATH, method="GET").respond_with_json(SCOPE)
    case = CASES["list_resource_instances"]
    serve_case(api, case)
    async with connected(settings) as client:
        refused = await client.call_tool("list_resource_instances", case.arguments)
        accepted = await client.call_tool("list_resource_instances", case.arguments)

    assert "request path" in error_text(refused)
    assert "private/environment" not in error_text(refused)
    assert payload(accepted) == case.expected
    assert recorded(api) == list(case.calls)


async def test_scope_response_that_is_not_an_object_is_an_error(
    api: HTTPServer, settings: Settings
) -> None:
    api.clear()
    api.expect_request(SCOPE_PATH, method="GET").respond_with_json(["proj-id", "env-id"])

    result = await call_tool(settings, "list_resource_instances", {})

    assert "not a JSON object" in error_text(result)
    assert recorded(api) == []


async def test_scope_lookup_error_hides_the_key(api: HTTPServer, settings: Settings) -> None:
    api.clear()
    api.expect_request(SCOPE_PATH, method="GET").respond_with_json(
        {"detail": f"invalid key {API_KEY}"}, status=401
    )

    result = await call_tool(settings, "list_resource_instances", {})

    text = error_text(result)
    assert "401" in text
    assert API_KEY not in text
    assert recorded(api) == []


async def test_non_json_response_is_a_tool_error(api: HTTPServer, settings: Settings) -> None:
    case = CASES["list_resource_instances"]
    serve_data(api, case.calls[-1], "<html>gateway</html>", status=200)

    result = await call_tool(settings, "list_resource_instances", case.arguments)

    text = error_text(result)
    assert "the response is not JSON" in text
    assert "gateway" not in text
    assert API_KEY not in text


async def test_http_error_uses_a_local_reason_without_the_body(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["list_resource_instances"]
    padding = "x" * 1990
    serve_data(api, case.calls[-1], f"{padding}{API_KEY} trailing", status=500)

    result = await call_tool(settings, "list_resource_instances", case.arguments)

    text = error_text(result)
    assert "HTTP 500: Internal Server Error" in text
    assert padding not in text
    assert API_KEY[:10] not in text


async def test_login_response_that_is_not_an_object_fails_before_the_elements_call(
    api: HTTPServer, settings: Settings
) -> None:
    case = CASES["create_operation_approval"]
    serve_json(api, login_call(), ["not", "an", "object"])
    serve_json(api, case.calls[-1], case.response)

    result = await call_tool(settings, "create_operation_approval", case.arguments)

    assert "not a JSON object" in error_text(result)
    assert recorded(api) == [login_call()]


@pytest.mark.parametrize("name", LIST_TOOLS)
@pytest.mark.parametrize(
    "listing", [{"items": []}, {"data": {"id": "x"}}, []], ids=["no-data", "data-object", "list"]
)
async def test_listing_without_a_data_list_is_an_error(
    api: HTTPServer, settings: Settings, name: str, listing: object
) -> None:
    serve_case(api, CASES[name], response=listing)

    result = await call_tool(settings, name, {})

    operation = name.replace("_", " ")
    assert (
        f"Permit API call to {operation} returned an unexpected shape: expected an object "
        "with a data list."
    ) in error_text(result)


async def test_unreachable_api_names_the_host() -> None:
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    settings = settings_for(f"http://127.0.0.1:{port}")

    result = await call_tool(settings, "list_resource_instances", {})

    text = error_text(result)
    assert "127.0.0.1" in text
    assert API_KEY not in text


async def test_check_permission_without_an_instance_checks_the_type(
    api: HTTPServer, pdp: HTTPServer, settings: Settings
) -> None:
    check = Call(
        "POST",
        PDP_PATH,
        body={
            "user": {"key": USER},
            "action": "read",
            "resource": {"type": RESOURCE, "tenant": TENANT},
            "context": {},
        },
    )
    serve_json(pdp, check, {"allow": False, "result": False})

    result = await call_tool(settings, "check_permission", {"action": "read"})

    assert payload(result) == {"allowed": False}
    assert recorded(pdp) == [check]
    assert api.log == []


@pytest.mark.parametrize(
    "answer",
    [{}, {"result": True}, {"allow": "true"}, {"allow": 1}, {"allow": None}, [True], ""],
    ids=["empty", "result-only", "string", "number", "null", "list", "no-body"],
)
async def test_check_permission_answer_without_a_boolean_allow_is_an_error(
    pdp: HTTPServer, settings: Settings, answer: object
) -> None:
    case = CASES["check_permission"]
    if answer == "":
        serve_data(pdp, case.calls[-1], "", status=200)
    else:
        serve_json(pdp, case.calls[-1], answer)

    result = await call_tool(settings, "check_permission", case.arguments)

    assert "without a boolean allow" in error_text(result)


async def test_check_permission_404_says_which_pdp_to_set(
    pdp: HTTPServer, settings: Settings
) -> None:
    case = CASES["check_permission"]
    serve_case(pdp, case, status=404, response={"detail": f"no route, key {API_KEY}"})

    result = await call_tool(settings, "check_permission", case.arguments)

    text = error_text(result)
    assert "PDP call to check permission returned HTTP 404: " in text
    assert "The URL in PERMIT_PDP_URL does not answer permission checks" in text
    assert "no route" not in text
    assert API_KEY not in text


@pytest.mark.parametrize("status", [400, 401, 403, 500, 501])
async def test_check_permission_other_errors_carry_no_hint(
    pdp: HTTPServer, settings: Settings, status: int
) -> None:
    case = CASES["check_permission"]
    serve_case(pdp, case, status=status, response={"detail": "boom"})

    result = await call_tool(settings, "check_permission", case.arguments)

    text = error_text(result)
    assert f"PDP call to check permission returned HTTP {status}: " in text
    assert "Permit API" not in text
    assert "PERMIT_PDP_URL" not in text


async def test_api_errors_name_the_permit_api(api: HTTPServer, settings: Settings) -> None:
    case = CASES["cancel_access_request"]
    serve_case(api, case, status=403, response={"detail": "no"})

    result = await call_tool(settings, "cancel_access_request", case.arguments)

    assert "Permit API call to cancel access request returned HTTP 403: " in error_text(result)
