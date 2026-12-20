"""The terminal client, Uvicorn and Gemini adapter with only loopback services."""

from __future__ import annotations

import asyncio
import io
import socket
from functools import partial
from typing import TYPE_CHECKING

import pytest
import uvicorn
from food_ordering import app, cli
from food_ordering.chat import gemini_client
from food_ordering.config import Config
from rich.console import Console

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
    for part in ({"functionCall": order}, {"text": "Order placed."}):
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
    assert permit.acting_users() == {"henry"}
    assert len(gemini.log) == 3
    sent = gemini.log[-1][0].get_json()
    result = sent["contents"][-1]["parts"][0]["functionResponse"]
    assert result["response"]["output"]["dish"] == "Cheese Pizza"
    assert result["response"]["output"]["used_approval"] is False
    assert token not in str(sent)
    assert "henry_password" not in str(sent)
