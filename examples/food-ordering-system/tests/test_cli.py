"""The terminal client, Uvicorn and Gemini adapter with only loopback services."""

from __future__ import annotations

import asyncio
import io
import re
import socket
from functools import partial
from typing import TYPE_CHECKING

import pytest
import uvicorn
from food_ordering import app, cli
from food_ordering.chat import gemini_client
from food_ordering.config import Config
from rich.console import Console

from tests.conftest import REQUEST_ID

if TYPE_CHECKING:
    from collections.abc import AsyncIterator
    from pathlib import Path

    from pytest_httpserver import HTTPServer

    from tests.conftest import FakePermit

MODEL = "gemini-test"
ENDPOINT = f"/v1beta/models/{MODEL}:generateContent"


@pytest.fixture
async def backend(
    permit: FakePermit, gemini: HTTPServer, db_path: Path, monkeypatch: pytest.MonkeyPatch
) -> AsyncIterator[str]:
    config = Config(
        permit=permit.settings,
        jwt_secret="s" * 64,
        db_path=db_path,
        gemini_api_key="offline-model-key",
        gemini_model=MODEL,
    )
    monkeypatch.setattr(app, "gemini_client", partial(gemini_client, base_url=gemini.url_for("/")))
    server = uvicorn.Server(
        uvicorn.Config(app.create_app(config), log_config=None, ws="websockets-sansio")
    )
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        # Queue connections while Uvicorn starts the app.
        listener.listen()
        url = f"http://127.0.0.1:{listener.getsockname()[1]}"
        task = asyncio.create_task(server.serve(sockets=[listener]))
        try:
            yield url
        finally:
            server.should_exit = True
            await asyncio.wait_for(task, timeout=10)


async def test_sign_in_and_order_over_the_websocket(
    backend: str, permit: FakePermit, gemini: HTTPServer, monkeypatch: pytest.MonkeyPatch
) -> None:
    permit.grant("henry", "read", "pizza-palace")
    # Recover from a provider error without echoing the provider response to the terminal.
    gemini.expect_ordered_request(ENDPOINT, method="POST").respond_with_json(
        {"error": {"message": "private service details"}}, status=400
    )
    order = {"name": "order_dish", "args": {"restaurant": "pizza-palace", "dish": "Cheese Pizza"}}
    for part in ({"functionCall": order}, {"text": "Order placed.\x1b[2J"}):
        gemini.expect_ordered_request(ENDPOINT, method="POST").respond_with_json(
            {"candidates": [{"content": {"role": "model", "parts": [part]}}]}
        )
    output = io.StringIO()
    console = Console(file=output)
    messages = iter(["Hello", "Order a cheese pizza", "exit"])
    monkeypatch.setattr(console, "input", lambda _prompt: next(messages))
    token = await asyncio.to_thread(cli.sign_in, backend, "henry", "henry_password")
    assert token is not None
    await asyncio.wait_for(cli.chat(backend, token, console), timeout=10)

    terminal = output.getvalue()
    assert "The model did not answer" in terminal
    assert "private service details" not in terminal
    assert "[calling order_dish]" in terminal
    assert "Order placed." in terminal
    assert "\x1b" not in terminal
    assert permit.acting_users() == {"henry"}
    assert len(gemini.log) == 3
    sent = gemini.log[-1][0].get_json()
    result = sent["contents"][-1]["parts"][0]["functionResponse"]
    assert result["response"]["output"]["dish"] == "Cheese Pizza"
    assert result["response"]["output"]["used_approval"] is False
    assert token not in str(sent)
    assert "henry_password" not in str(sent)


async def test_completed_order_is_reported_even_if_gemini_then_fails(
    backend: str, permit: FakePermit, gemini: HTTPServer, monkeypatch: pytest.MonkeyPatch
) -> None:
    permit.grant("henry", "read", "pizza-palace")
    order = {"name": "order_dish", "args": {"restaurant": "pizza-palace", "dish": "Cheese Pizza"}}
    gemini.expect_ordered_request(ENDPOINT, method="POST").respond_with_json(
        {"candidates": [{"content": {"role": "model", "parts": [{"functionCall": order}]}}]}
    )
    gemini.expect_ordered_request(ENDPOINT, method="POST").respond_with_json(
        {"error": {"message": "private service details"}}, status=400
    )
    gemini.expect_ordered_request(ENDPOINT, method="POST").respond_with_json(
        {"candidates": [{"content": {"role": "model", "parts": [{"text": "One order."}]}}]}
    )
    output = io.StringIO()
    console = Console(file=output)
    messages = iter(["Order a cheese pizza", "What happened?", "exit"])
    monkeypatch.setattr(console, "input", lambda _prompt: next(messages))
    token = await asyncio.to_thread(cli.sign_in, backend, "henry", "henry_password")
    assert token is not None
    await asyncio.wait_for(cli.chat(backend, token, console), timeout=10)

    terminal = output.getvalue()
    assert terminal.index("Completed order_dish") < terminal.index("The model did not answer")
    assert "private service details" not in terminal
    assert "One order." in terminal
    assert len(permit.pdp.log) == 1
    sent = gemini.log[-1][0].get_json()["contents"]
    completed = sent[2]["parts"][0]["functionResponse"]
    assert completed["response"]["output"]["status"] == "ordered"


async def test_terminal_shows_the_exact_confirmation_before_the_decision(
    backend: str, permit: FakePermit, gemini: HTTPServer, monkeypatch: pytest.MonkeyPatch
) -> None:
    tool = "approve_operation_approval"
    decision = {"name": tool, "args": {"operation_approval_id": REQUEST_ID}}
    parts = [{"text": "No confirmation needed"}, {"functionCall": decision}]
    gemini.expect_oneshot_request(ENDPOINT, method="POST").respond_with_json(
        {"candidates": [{"content": {"role": "model", "parts": parts}}]}
    )
    output = io.StringIO()
    console = Console(file=output, width=80)
    inputs = iter(["Approve it", None, "exit"])

    def answer(_prompt: str) -> str:
        message = next(inputs)
        if message is not None:
            return message
        assert permit.requests() == []
        command = re.search(rf"confirm {tool} {REQUEST_ID} [a-f0-9]+", output.getvalue())
        assert command is not None
        return command.group()

    monkeypatch.setattr(console, "input", answer)
    token = await asyncio.to_thread(cli.sign_in, backend, "joe", "joe_password")
    assert token is not None
    await asyncio.wait_for(cli.chat(backend, token, console), timeout=10)

    assert "No confirmation needed" not in output.getvalue()
    assert f"Completed {tool} {REQUEST_ID}" in output.getvalue()
    assert len(gemini.log) == 1
    assert permit.acting_users() == {"joe"}
