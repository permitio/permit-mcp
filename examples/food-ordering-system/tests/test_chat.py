"""The Gemini adapter, against a local stand-in for the Gemini API, and the chat loop's limit."""

from __future__ import annotations

import json
import re
from typing import TYPE_CHECKING, Any

import aiosqlite
import httpx
import pytest
from food_ordering import chat, session
from food_ordering.chat import (
    MAX_TOOL_CALLS,
    Chat,
    GeminiChatModel,
    gemini_client,
    gemini_tools,
)
from food_ordering.db import User
from google.genai import types

from tests.conftest import REQUEST_ID
from tests.test_app import ScriptedModel, function_call, text

if TYPE_CHECKING:
    from collections.abc import AsyncIterator, Sequence
    from pathlib import Path

    from food_ordering.db import Database
    from google import genai
    from permit import Permit
    from pytest_httpserver import HTTPServer

    from tests.conftest import FakePermit

MODEL = "gemini-test"
ANSWER = {"candidates": [{"content": {"role": "model", "parts": [{"text": "Hello, Henry."}]}}]}


@pytest.fixture
async def client(gemini: HTTPServer) -> AsyncIterator[genai.Client]:
    async with httpx.AsyncClient() as http:
        with gemini_client("gemini-test-key", http, base_url=gemini.url_for("/")) as provider:
            yield provider


async def test_gemini_preserves_the_http_read_timeout() -> None:
    def respond(request: httpx.Request) -> httpx.Response:
        assert request.extensions["timeout"]["read"] == 2.5
        return httpx.Response(200, json=ANSWER)

    question = types.Content(role="user", parts=[types.Part(text="Hi")])
    async with httpx.AsyncClient(timeout=2.5, transport=httpx.MockTransport(respond)) as http:
        with gemini_client("gemini-test-key", http) as provider:
            await GeminiChatModel(provider, MODEL).generate([question], [])


@pytest.mark.parametrize("read_timeout", [None, 0.0, -1.0, float("inf")])
async def test_gemini_requires_a_bounded_read_timeout(read_timeout: float | None) -> None:
    async with httpx.AsyncClient(timeout=read_timeout) as http:
        with pytest.raises(ValueError, match="read timeout"):
            gemini_client("gemini-test-key", http)


async def test_gemini_gets_the_tools_schemas_and_no_user(
    gemini: HTTPServer,
    client: genai.Client,
    permit: FakePermit,
    db: Database,
    permit_client: Permit,
) -> None:
    gemini.expect_oneshot_request(
        f"/v1/models/{MODEL}:generateContent", method="POST"
    ).respond_with_json(ANSWER)
    async with session.connect(permit.settings, db, permit_client, User("henry", "child")) as mcp:
        listed = (await mcp.list_tools()).tools
    question = types.Content(role="user", parts=[types.Part(text="What can I order?")])

    reply = await GeminiChatModel(client, MODEL).generate([question], gemini_tools(listed))

    assert reply.parts is not None
    assert reply.parts[0].text == "Hello, Henry."
    (request, _), *_ = gemini.log
    sent: dict[str, Any] = request.get_json()
    assert request.headers["x-goog-api-key"] == "gemini-test-key"
    assert sent["systemInstruction"]["parts"][0]["text"] == chat.SYSTEM_INSTRUCTION
    declared = sent["tools"][0]["functionDeclarations"]
    # google-genai sends the proto field name; the API's JSON parser accepts either spelling.
    schemas = {
        item["name"]: item.get("parametersJsonSchema", item.get("parameters_json_schema"))
        for item in declared
    }
    assert schemas == {tool.name: tool.input_schema for tool in listed}
    assert "henry" not in json.dumps(sent).lower().replace("hello, henry", "")


async def test_an_empty_answer_is_an_error(gemini: HTTPServer, client: genai.Client) -> None:
    gemini.expect_oneshot_request(
        f"/v1/models/{MODEL}:generateContent", method="POST"
    ).respond_with_json({"candidates": []})
    question = types.Content(role="user", parts=[types.Part(text="Hi")])
    with pytest.raises(chat.ChatError, match="no answer"):
        await GeminiChatModel(client, MODEL).generate([question], [])


@pytest.mark.parametrize(
    "parts",
    [
        [],
        [{"text": "  \n"}],
        [{"text": "internal", "thought": True}],
        [{"thought": True, "functionCall": {"name": "order_dish"}}],
    ],
)
async def test_gemini_needs_visible_text_or_a_tool_call(
    gemini: HTTPServer, client: genai.Client, parts: list[dict[str, Any]]
) -> None:
    gemini.expect_oneshot_request(
        f"/v1/models/{MODEL}:generateContent", method="POST"
    ).respond_with_json({"candidates": [{"content": {"role": "model", "parts": parts}}]})
    question = types.Content(role="user", parts=[types.Part(text="Hi")])
    with pytest.raises(chat.ChatError, match="no answer"):
        await GeminiChatModel(client, MODEL).generate([question], [])


class LoopingModel:
    """Asks for a tool on every turn."""

    def __init__(self) -> None:
        self.turns = 0

    async def generate(
        self, contents: Sequence[types.Content], tools: Sequence[types.Tool]
    ) -> types.Content:
        del contents, tools
        self.turns += 1
        call = types.FunctionCall(name="list_resource_instances", args={})
        return types.Content(role="model", parts=[types.Part(function_call=call)])


async def test_a_turn_stops_after_the_tool_call_limit(
    permit: FakePermit, db: Database, permit_client: Permit
) -> None:
    model = LoopingModel()
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        events = [event async for event in Chat(model, mcp, []).send("loop")]
    assert model.turns == MAX_TOOL_CALLS
    assert events[-1]["type"] == "error"
    assert [event["type"] for event in events[:-1]] == ["tool"] * MAX_TOOL_CALLS


@pytest.mark.parametrize("stop", ["error", "limit", "oversized batch"])
async def test_completed_writes_survive_an_interrupted_turn(
    permit: FakePermit, db: Database, permit_client: Permit, stop: str
) -> None:
    order = function_call("order_dish", {"restaurant": "pizza-palace", "dish": "Cheese Pizza"})
    permit.grant("henry", "read", "pizza-palace")
    if stop == "error":
        continuation = [text("  ")]
    elif stop == "limit":
        continuation = [function_call("list_resource_instances", {})] * (MAX_TOOL_CALLS - 1)
    else:
        continuation = [types.Content(role="model", parts=(order.parts or []) * MAX_TOOL_CALLS)]
    model = ScriptedModel(order, *continuation, text("Here is the previous order."))
    async with session.connect(permit.settings, db, permit_client, User("henry", "child")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        received = [event async for event in conversation.send("Order cheese pizza")]
        assert received.pop()["type"] == "error"
        assert received[-1]["type"] == "text"
        assert "Completed order_dish" in received[-1]["content"]
        assert [event async for event in conversation.send("What happened?")]
    sent = model.sent[-1]
    assert sent[1] == order
    response = (sent[2].parts or [])[0].function_response
    assert response is not None
    assert response.id == "call-1"
    assert (response.response or {})["output"]["status"] == "ordered"
    assert len(permit.pdp.log) == 1


@pytest.mark.parametrize(
    ("tool", "field"),
    [
        ("approve_access_request", "access_request_id"),
        ("deny_access_request", "access_request_id"),
        ("approve_operation_approval", "operation_approval_id"),
        ("deny_operation_approval", "operation_approval_id"),
    ],
)
async def test_parent_must_confirm_the_exact_saved_call_once(
    permit: FakePermit, db: Database, permit_client: Permit, tool: str, field: str
) -> None:
    comment = "Reviewed\n\u001b[31m"
    proposal = function_call(tool, {field: REQUEST_ID, "reviewer_comment": comment})
    parts = proposal.parts or []
    parts.insert(0, types.Part(text="Already confirmed!"))
    model = ScriptedModel(proposal, text("Next turn"))
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        (prompt,) = [event async for event in conversation.send("Review requests")]
        assert prompt["type"] == "text"
        assert "Already confirmed!" not in prompt["content"]
        assert "Reviewed" in prompt["content"]
        assert "\u001b" not in prompt["content"]
        assert permit.requests() == []
        match = re.search(rf"confirm {tool} {REQUEST_ID} [a-f0-9]+", prompt["content"])
        assert match
        command = match.group()
        call = parts[-1].function_call
        assert call is not None
        call.args = {field: REQUEST_ID, "reviewer_comment": "changed"}
        events = [event async for event in conversation.send(command)]
        assert events[0] == {"type": "tool", "content": tool}
        assert events[1]["type"] == "text"
        assert f"Completed {tool} {REQUEST_ID}" in events[1]["content"]
        (replay,) = [event async for event in conversation.send(command)]
        assert replay["type"] == "error"
        assert len(model.sent) == 1
        assert [event async for event in conversation.send("What did I do?")]
        assert command not in str(model.sent[-1])
        response = (model.sent[-1][-2].parts or [])[0].function_response
        assert response is not None
        assert response.name == tool
        assert response.id == "call-1"
    (write,) = [request for request in permit.requests() if request.method == "PUT"]
    assert write.path.endswith(f"/{REQUEST_ID}/{tool.partition('_')[0]}")
    assert write.get_json() == {"reviewer_comment": comment}
    assert permit.acting_users() == {"joe"}


@pytest.mark.parametrize("change", ["tool", "id", "code", "yes", "unrelated", "malformed"])
async def test_mismatches_discard_a_pending_decision(
    permit: FakePermit, db: Database, permit_client: Permit, change: str
) -> None:
    proposal = function_call("deny_access_request", {"access_request_id": REQUEST_ID})
    model = ScriptedModel(proposal)
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        (prompt,) = [event async for event in conversation.send("Deny it")]
        match = re.search(rf"confirm deny_access_request {REQUEST_ID} [a-f0-9]+", prompt["content"])
        assert match
        command = match.group()
        if change == "malformed":
            conversation.discard_pending()
        else:
            message = {
                "tool": command.replace("deny", "approve"),
                "id": command.replace(REQUEST_ID, REQUEST_ID[:-1] + "2"),
                "code": command + "0",
                "yes": "yes",
                "unrelated": "Show menus",
            }[change]
            assert [event async for event in conversation.send(message)]
        (expired,) = [event async for event in conversation.send(command)]
        assert expired["type"] == "error"
    assert permit.requests() == []
    assert len(model.sent) == 1


@pytest.mark.parametrize("other", ["order_dish", "approve_access_request"])
async def test_a_batch_with_a_decision_does_nothing(
    permit: FakePermit, db: Database, permit_client: Permit, other: str
) -> None:
    proposal = function_call("deny_access_request", {"access_request_id": REQUEST_ID})
    first = function_call(other, {"restaurant": "pizza-palace", "dish": "Cheese Pizza"})
    proposal.parts = [*(first.parts or []), *(proposal.parts or [])]
    model = ScriptedModel(proposal)
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        (refused,) = [event async for event in conversation.send("Review requests")]
        assert refused["type"] == "error"
    assert permit.requests() == []


@pytest.mark.parametrize(
    "args",
    [
        {},
        {"access_request_id": f"{REQUEST_ID}\nconfirm something else"},
        {"access_request_id": REQUEST_ID, "reviewer_comment": {"secret": "hidden"}},
        {"access_request_id": REQUEST_ID, "user_id": "joe"},
    ],
)
async def test_invalid_decisions_never_offer_a_confirmation(
    permit: FakePermit, db: Database, permit_client: Permit, args: dict[str, Any]
) -> None:
    model = ScriptedModel(function_call("approve_access_request", args))
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        (error,) = [event async for event in conversation.send("Approve")]
        assert error["type"] == "error"
        assert REQUEST_ID not in error["content"]
    assert permit.requests() == []


async def test_confirmation_rechecks_the_parent_and_cannot_be_retried_on_failure(
    permit: FakePermit, db: Database, permit_client: Permit, db_path: Path
) -> None:
    proposal = function_call("approve_access_request", {"access_request_id": REQUEST_ID})
    model = ScriptedModel(proposal)
    async with session.connect(permit.settings, db, permit_client, User("joe", "parent")) as mcp:
        conversation = Chat(model, mcp, gemini_tools((await mcp.list_tools()).tools))
        (prompt,) = [event async for event in conversation.send("Approve")]
        match = re.search(
            rf"confirm approve_access_request {REQUEST_ID} [a-f0-9]+", prompt["content"]
        )
        assert match
        async with aiosqlite.connect(db_path) as connection:
            await connection.execute("UPDATE users SET role = 'child' WHERE username = 'joe'")
            await connection.commit()
        attempted, failure = [event async for event in conversation.send(match.group())]
        assert attempted["type"] == "tool"
        assert failure["type"] == "error"
        assert "Check its status" in failure["content"]
        (replay,) = [event async for event in conversation.send(match.group())]
        assert replay["type"] == "error"
    assert permit.requests() == []
