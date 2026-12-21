"""Secrets never reach log output, even at DEBUG."""

from __future__ import annotations

import asyncio
import json
import logging
import sys
import threading
from dataclasses import replace
from typing import TYPE_CHECKING
from uuid import uuid4

import pytest
from werkzeug import Response

from permit_mcp._log import (
    RECENT_SECRETS,
    REDACTED,
    configure_cli_logging,
    get_logger,
    redact,
    redact_recent,
    scrub,
)
from permit_mcp.permit_api import PermitApi
from tests.support import (
    API_KEY,
    APPROVAL_RECORD,
    CASES,
    ELEMENT_TOKEN,
    OA_PATH,
    USER,
    connected,
    error_text,
    login_call,
    payload,
    serve_case,
    serve_json,
    serve_metadata,
)

if TYPE_CHECKING:
    from collections.abc import Iterator

    from pytest_httpserver import HTTPServer
    from werkzeug import Request

    from permit_mcp import Settings
    from tests.conftest import RecordList


async def test_tool_calls_never_log_secrets(
    api: HTTPServer,
    settings: Settings,
    permit_logs: RecordList,
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.DEBUG)
    approve = CASES["approve_operation_approval"]
    create = CASES["create_access_request"]
    serve_case(api, approve)
    serve_case(api, create, status=500, response={"detail": f"{API_KEY} {ELEMENT_TOKEN}"})

    async with connected(settings) as client:
        ok = await client.call_tool("approve_operation_approval", approve.arguments)
        failed = await client.call_tool("create_access_request", create.arguments)

    assert payload(ok) == approve.expected
    assert "500" in error_text(failed)
    for text in (permit_logs.text, caplog.text):
        assert API_KEY not in text
        assert ELEMENT_TOKEN not in text


def test_secret_logged_directly_is_redacted(settings: Settings, permit_logs: RecordList) -> None:
    marker = f"probe-{uuid4().hex}"
    replace(settings, api_key=marker)
    logger = logging.getLogger("permit_mcp")

    logger.warning("positional %s", marker)
    logger.warning("mapping %(value)s", {"value": marker})
    logger.warning("inline " + marker)  # noqa: G003 - exercising a preformatted message

    assert marker not in permit_logs.text
    assert [record.getMessage() for record in permit_logs.records] == [
        f"{kind} {REDACTED}" for kind in ("positional", "mapping", "inline")
    ]


def test_traceback_is_redacted(permit_logs: RecordList) -> None:
    redact(API_KEY)
    logger = get_logger("tests.logging")

    try:
        message = f"rejected key {API_KEY}"
        raise RuntimeError(message)  # noqa: TRY301 - the traceback is what is under test
    except RuntimeError:
        logger.exception("call failed")

    assert "RuntimeError: rejected key [REDACTED]" in permit_logs.text
    assert API_KEY not in permit_logs.text


def test_malformed_format_is_redacted(permit_logs: RecordList) -> None:
    marker = f"probe-{uuid4().hex}"
    redact(marker)

    get_logger("tests.logging").warning("value %d", marker)

    assert len(permit_logs.records) == 1
    assert "value %d" in permit_logs.text
    assert REDACTED in permit_logs.text
    assert marker not in permit_logs.text


def test_stack_info_is_redacted(permit_logs: RecordList) -> None:
    redact(API_KEY)
    logger = get_logger("tests.logging")
    record = logger.makeRecord(
        logger.name,
        logging.WARNING,
        __file__,
        1,
        "with a stack",
        (),
        None,
        sinfo=f"Stack (most recent call last):\n  token={API_KEY}",
    )

    logger.handle(record)

    assert f"token={REDACTED}" in permit_logs.text
    assert API_KEY not in permit_logs.text


@pytest.fixture
def root_logging() -> Iterator[None]:
    """Restore the root logger's handlers and level after a test configures it."""
    root = logging.getLogger()
    handlers, level = list(root.handlers), root.level
    root.handlers.clear()
    yield
    root.handlers[:] = handlers
    root.setLevel(level)


@pytest.mark.usefixtures("root_logging")
def test_cli_logging_redacts_the_records_of_other_libraries(
    capsys: pytest.CaptureFixture[str],
) -> None:
    marker = f"probe-{uuid4().hex}"
    redact(marker)
    logging.getLogger().addHandler(logging.StreamHandler(sys.stdout))
    configure_cli_logging()
    configure_cli_logging()

    logging.getLogger("mcp.server.lowlevel").warning("token %s", marker)
    logging.getLogger("aiohttp.client").error("request failed for %s", marker)
    print("protocol", file=sys.stdout)  # noqa: T201 - stdout must stay free of log records

    captured = capsys.readouterr()
    assert captured.err.count("WARNING mcp.server.lowlevel: token [REDACTED]") == 1
    assert "ERROR aiohttp.client: request failed for [REDACTED]" in captured.err
    assert marker not in captured.err
    assert captured.out == "protocol\n"


def test_recent_secrets_are_bounded() -> None:
    redact(API_KEY)
    tokens = [f"recent-{uuid4().hex}" for _ in range(RECENT_SECRETS + 1)]

    for token in tokens:
        redact_recent(token)

    assert scrub(tokens[0]) == tokens[0]
    assert scrub(tokens[1]) == REDACTED
    assert scrub(tokens[-1]) == REDACTED
    assert scrub(API_KEY) == REDACTED


def test_recent_secret_that_is_also_permanent_stays_redacted() -> None:
    permanent = f"permanent-{uuid4().hex}"
    redact(permanent)
    redact_recent(permanent)

    for _ in range(RECENT_SECRETS):
        redact_recent(f"recent-{uuid4().hex}")

    assert scrub(permanent) == REDACTED


@pytest.mark.parametrize(
    "echo",
    [
        "test%2Blogin%2ftoken%3d",
        r"test+login\/token=",
        r"\u0074est\u002blogin\u002Ftoken\u003d",
        r"test%2blogin\/token%3D",
    ],
)
def test_encoded_credentials_are_redacted(echo: str, permit_logs: RecordList) -> None:
    redact_recent("test+login/token=")
    message = f"denied {echo}%0A"

    get_logger("tests.logging").error("error %s", message)

    assert scrub(message) == f"denied {REDACTED}%0A"
    assert f"error denied {REDACTED}%0A" in permit_logs.text
    assert echo not in permit_logs.text


def test_unrelated_escapes_are_preserved() -> None:
    redact(API_KEY)
    message = r"usage 80%: path%2Fto%2Bfile%0A, slash \/ and \u0041"

    assert scrub(message) == message


async def test_in_flight_token_survives_cache_rotation_and_cancellation(
    api: HTTPServer, settings: Settings
) -> None:
    serve_metadata(api)
    token = f"active-{uuid4().hex}"
    serve_json(api, login_call(), {"element_bearer_token": token})
    entered = threading.Barrier(3)
    release = threading.Event()

    def stall(_request: Request) -> Response:
        entered.wait(10)
        release.wait(10)
        return Response(json.dumps(APPROVAL_RECORD), mimetype="application/json")

    api.expect_request(OA_PATH, method="POST").respond_with_handler(stall)
    client = PermitApi(settings)
    try:
        async with asyncio.TaskGroup() as group:
            calls = [
                group.create_task(
                    client.create_operation_approval(USER, reason="testing", resource_instance=None)
                )
                for _ in range(2)
            ]
            try:
                await asyncio.to_thread(entered.wait, 10)
                for _ in range(RECENT_SECRETS):
                    redact_recent(f"recent-{uuid4().hex}")
                calls[0].cancel()
                with pytest.raises(asyncio.CancelledError):
                    await calls[0]
                assert scrub(token) == REDACTED
            finally:
                release.set()
    finally:
        await client.aclose()

    assert scrub(token) == token
