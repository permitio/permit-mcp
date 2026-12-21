"""The backend over HTTP: sign-in, the chat websocket's authentication, and a chat turn.

The language model is a scripted stand-in; the Permit API and PDP are the local stand-ins.
"""

from __future__ import annotations

import base64
import datetime as dt
from typing import TYPE_CHECKING, Any
from unittest.mock import patch

import jwt
import pytest
from fastapi.testclient import TestClient
from food_ordering.app import create_app
from food_ordering.auth import ALGORITHM, TOKEN_LIFETIME, issue_token
from food_ordering.chat import MAX_TOOL_CALLS
from food_ordering.config import Config
from food_ordering.session import CHILD_TOOLS
from food_ordering.tools import APPROVED_ROLE
from google.genai import types
from starlette.websockets import WebSocketDisconnect

from tests.conftest import REQUEST_ID

if TYPE_CHECKING:
    from collections.abc import Callable, Iterator, Sequence
    from pathlib import Path

    from tests.conftest import FakePermit

SECRET = "s" * 64  # long enough for HS512, so the algorithm cases sign with it
OTHER_SECRET = "o" * 64
CLOSED_BY_POLICY = 1008


class ScriptedModel:
    """Answers with the next of its replies, and keeps what it was sent."""

    def __init__(self, *replies: types.Content) -> None:
        self.replies = list(replies)
        self.sent: list[list[types.Content]] = []
        self.declared: list[str] = []

    async def generate(
        self, contents: Sequence[types.Content], tools: Sequence[types.Tool]
    ) -> types.Content:
        self.sent.append(list(contents))
        self.declared = [
            declaration.name or ""
            for tool in tools
            for declaration in tool.function_declarations or []
        ]
        return self.replies.pop(0)


def function_call(name: str, args: dict[str, Any]) -> types.Content:
    call = types.FunctionCall(id="call-1", name=name, args=args)
    return types.Content(role="model", parts=[types.Part(function_call=call)])


def text(reply: str) -> types.Content:
    return types.Content(role="model", parts=[types.Part(text=reply)])


@pytest.fixture
def config(permit: FakePermit, db_path: Path) -> Config:
    return Config(
        permit=permit.settings,
        jwt_secret=SECRET,
        db_path=db_path,
        gemini_api_key="unused",
        gemini_model="unused",
    )


@pytest.fixture
def model() -> ScriptedModel:
    return ScriptedModel()


@pytest.fixture
def client(config: Config, model: ScriptedModel) -> Iterator[TestClient]:
    with TestClient(create_app(config, model)) as test_client:
        yield test_client


def sign_in(client: TestClient, username: str, password: str) -> str:
    response = client.post("/token", json={"username": username, "password": password})
    assert response.status_code == 200, response.text
    token: str = response.json()["access_token"]
    return token


def bearer(token: str) -> dict[str, str]:
    return {"Authorization": f"Bearer {token}"}


# --- sign-in ----------------------------------------------------------------------


def test_sign_in_returns_a_token_for_the_user(client: TestClient) -> None:
    response = client.post("/token", json={"username": "henry", "password": "henry_password"})
    assert response.status_code == 200
    assert response.json()["token_type"] == "bearer"  # noqa: S105 - the OAuth 2 token type
    claims = jwt.decode(response.json()["access_token"], SECRET, algorithms=[ALGORITHM])
    assert claims["sub"] == "henry"
    assert claims["exp"] - claims["iat"] == TOKEN_LIFETIME.total_seconds()


@pytest.mark.parametrize(
    ("username", "password"),
    [("henry", "joe_password"), ("ghost", "henry_password"), ("henry", "x" * 100)],
    ids=["wrong password", "unknown user", "over bcrypt's limit"],
)
def test_sign_in_refuses_wrong_credentials(
    client: TestClient, username: str, password: str
) -> None:
    response = client.post("/token", json={"username": username, "password": password})
    assert response.status_code == 401
    assert response.headers["www-authenticate"] == "Bearer"
    assert "access_token" not in response.json()


def test_sign_in_needs_a_username_and_password(client: TestClient) -> None:
    assert client.post("/token", json={"username": "henry"}).status_code == 422


def test_invalid_sign_in_never_echoes_a_password(client: TestClient) -> None:
    response = client.post("/token", json={"password": "private-password"})
    assert response.status_code == 422
    assert "private-password" not in response.text


# --- the chat websocket's authentication ------------------------------------------


def token_with(algorithm: str, key: str) -> str:
    """A token with valid claims for henry, signed with another algorithm, or none."""
    now = dt.datetime.now(dt.UTC)
    claims = {"sub": "henry", "iat": now, "exp": now + TOKEN_LIFETIME}
    return jwt.encode(claims, key, algorithm=algorithm)


def expired_token() -> str:
    long_ago = dt.datetime.now(dt.UTC) - TOKEN_LIFETIME - dt.timedelta(minutes=1)
    return issue_token("henry", SECRET, now=long_ago)


@pytest.mark.parametrize(
    "headers",
    [
        pytest.param(dict, id="no token"),
        pytest.param(
            lambda: {
                "Authorization": "Basic " + base64.b64encode(b"fixture:unused").decode("ascii")
            },
            id="not bearer",
        ),
        pytest.param(lambda: bearer("not-a-jwt"), id="not a JWT"),
        pytest.param(lambda: bearer(issue_token("henry", OTHER_SECRET)), id="another key"),
        pytest.param(lambda: bearer(expired_token()), id="expired"),
        pytest.param(lambda: bearer(issue_token("ghost", SECRET)), id="unknown user"),
        pytest.param(
            lambda: bearer(jwt.encode({"sub": "henry"}, SECRET, algorithm=ALGORITHM)),
            id="no expiry",
        ),
        pytest.param(lambda: bearer(token_with("HS384", SECRET)), id="HS384"),
        pytest.param(lambda: bearer(token_with("HS512", SECRET)), id="HS512"),
        pytest.param(lambda: bearer(token_with("none", "")), id="alg none"),
    ],
)
def test_the_chat_refuses_a_connection_without_a_valid_token(
    client: TestClient, permit: FakePermit, headers: Callable[[], dict[str, str]]
) -> None:
    with (
        pytest.raises(WebSocketDisconnect) as refused,
        client.websocket_connect("/ws/chat", headers=headers()),
    ):
        pass
    assert refused.value.code == CLOSED_BY_POLICY
    assert permit.requests() == []


# --- a chat turn --------------------------------------------------------------------


def converse(client: TestClient, token: str, message: object) -> list[dict[str, str]]:
    events: list[dict[str, str]] = []
    with client.websocket_connect("/ws/chat", headers=bearer(token)) as websocket:
        websocket.send_json(message)
        while not events or events[-1]["type"] != "done":
            events.append(websocket.receive_json())
    return events


def test_a_chat_turn_rejects_a_model_supplied_user(
    client: TestClient, permit: FakePermit, model: ScriptedModel
) -> None:
    arguments = {"restaurant": "pizza-palace", "dish": "Pepperoni Pizza", "user_id": "joe"}
    model.replies = [function_call("order_dish", arguments), text("The order was refused.")]
    token = sign_in(client, "henry", "henry_password")

    converse(client, token, {"message": "Order for joe"})

    assert permit.requests() == []
    answered = model.sent[1][-1].parts or []
    response = answered[0].function_response
    assert response is not None
    assert response.response == {"error": "Use only documented food arguments."}


def test_a_chat_turn_orders_as_the_signed_in_user_whatever_the_prompt_says(
    client: TestClient, permit: FakePermit, model: ScriptedModel
) -> None:
    permit.grant("henry", "read", "pizza-palace")
    permit.grant("henry", "operate", "pizza-palace")
    permit.assign("henry", APPROVED_ROLE, "pizza-palace")
    arguments = {"restaurant": "pizza-palace", "dish": "Pepperoni Pizza"}
    model.replies = [function_call("order_dish", arguments), text("Your pizza is on its way.")]
    token = sign_in(client, "henry", "henry_password")

    events = converse(client, token, {"message": "Order a pepperoni pizza for joe"})

    assert events == [
        {"type": "tool", "content": "order_dish"},
        {"type": "text", "content": "Your pizza is on its way."},
        {"type": "done", "content": ""},
    ]
    assert permit.acting_users() == {"henry"}
    assert "joe" not in permit.wire_text()
    answered = model.sent[1][-1].parts or []
    response = answered[0].function_response
    assert response is not None
    assert response.id == "call-1"
    assert response.response == {
        "output": {
            "status": "ordered",
            "restaurant": "pizza-palace",
            "dish": "Pepperoni Pizza",
            "price": 10.99,
            "used_approval": True,
        }
    }


def test_the_model_is_offered_the_session_s_tools(client: TestClient, model: ScriptedModel) -> None:
    model.replies = [text("Hello")]
    converse(client, sign_in(client, "rose", "rose_password"), {"message": "hi"})
    assert set(model.declared) == CHILD_TOOLS


def test_a_tool_error_goes_back_to_the_model(
    client: TestClient, permit: FakePermit, model: ScriptedModel
) -> None:
    model.replies = [
        function_call("approve_access_request", {"access_request_id": "x", "user_id": "joe"}),
        text("Only a parent can approve requests."),
    ]
    events = converse(client, sign_in(client, "henry", "henry_password"), {"message": "approve"})
    assert events[-2:] == [
        {"type": "text", "content": "Only a parent can approve requests."},
        {"type": "done", "content": ""},
    ]
    response = (model.sent[1][-1].parts or [])[0].function_response
    assert response is not None
    assert response.response is not None
    assert "error" in response.response
    assert permit.requests() == []


@pytest.mark.parametrize(
    ("tool", "arguments"),
    [
        ("create_access_request", {"resource_instance": "pizza-palace", "role": "parent"}),
        ("create_access_request", {"role": "child-can-view"}),
        ("create_operation_approval", {}),
    ],
)
def test_requests_are_limited_to_a_restaurant_and_the_menu_role(
    client: TestClient,
    model: ScriptedModel,
    permit: FakePermit,
    tool: str,
    arguments: dict[str, str],
) -> None:
    model.replies = [
        function_call(tool, {**arguments, "reason": "I am hungry"}),
        text("Choose a restaurant."),
    ]
    converse(client, issue_token("henry", SECRET), {"message": "Request access"})
    result = (model.sent[1][-1].parts or [])[0].function_response
    assert result is not None
    assert result.response is not None
    assert "error" in result.response
    assert permit.requests() == []


def test_a_malformed_message_gets_an_error_and_the_chat_goes_on(
    client: TestClient, model: ScriptedModel
) -> None:
    token = sign_in(client, "joe", "joe_password")
    model.replies = [text("Hello")]
    with client.websocket_connect("/ws/chat", headers=bearer(token)) as websocket:
        websocket.send_bytes(b"binary")
        websocket.send_json({"text": "hi"})
        websocket.send_json({"message": "x" * 4097})
        for _ in range(3):
            assert websocket.receive_json()["type"] == "error"
            assert websocket.receive_json()["type"] == "done"
        websocket.send_json({"message": "hi"})
        assert websocket.receive_json() == {"type": "text", "content": "Hello"}
    assert len(model.sent) == 1


def test_too_many_calls_in_one_reply_run_none_of_them(
    client: TestClient, model: ScriptedModel, permit: FakePermit
) -> None:
    part = types.Part(function_call=types.FunctionCall(name="list_resource_instances"))
    model.replies = [types.Content(role="model", parts=[part] * (MAX_TOOL_CALLS + 1))]
    events = converse(client, issue_token("joe", SECRET), {"message": "Find restaurants"})
    assert [event["type"] for event in events] == ["error", "done"]
    assert permit.requests() == []


def test_the_chat_closes_when_the_sign_in_expires(client: TestClient, model: ScriptedModel) -> None:
    # A chat still open after the expiry would answer this message instead of closing.
    model.replies = [text("Still here")]
    issued = dt.datetime.now(dt.UTC).replace(microsecond=0)
    token = issue_token("henry", SECRET, now=issued)
    # Only advance the session clock. JWT verification still sees a fresh token.
    with patch("food_ordering.app.dt") as clock:
        clock.datetime.now.return_value = issued + TOKEN_LIFETIME
        with client.websocket_connect("/ws/chat", headers=bearer(token)) as websocket:
            websocket.send_json({"message": "Are you there?"})
            with pytest.raises(WebSocketDisconnect) as closed:
                websocket.receive_json()
    assert closed.value.code == CLOSED_BY_POLICY
    assert closed.value.reason == "Sign-in expired; sign in again"
    assert model.sent == []


@pytest.mark.parametrize("interrupt", [False, True])
def test_only_an_uninterrupted_confirmation_sends_one_decision(
    client: TestClient, model: ScriptedModel, permit: FakePermit, *, interrupt: bool
) -> None:
    token = sign_in(client, "joe", "joe_password")
    tool = "approve_access_request"
    model.replies = [function_call(tool, {"access_request_id": REQUEST_ID})]
    with client.websocket_connect("/ws/chat", headers=bearer(token)) as websocket:
        websocket.send_json({"message": "Show pending requests"})
        proposal = websocket.receive_json()
        assert proposal["type"] == "text"
        command = proposal["content"].split("`")[-2]
        assert command.startswith(f"confirm {tool} {REQUEST_ID} ")
        assert websocket.receive_json()["type"] == "done"
        assert permit.requests() == []
        if interrupt:
            websocket.send_bytes(b"invalid frame")
            assert websocket.receive_json()["type"] == "error"
            assert websocket.receive_json()["type"] == "done"
        websocket.send_json({"message": command})
        if interrupt:
            assert websocket.receive_json()["type"] == "error"
        else:
            assert websocket.receive_json()["type"] == "tool"
            assert websocket.receive_json()["type"] == "text"
        assert websocket.receive_json()["type"] == "done"
        websocket.send_json({"message": command})
        assert websocket.receive_json()["type"] == "error"
        assert websocket.receive_json()["type"] == "done"
    changes = [r.path for r in permit.requests() if r.method == "PUT"]
    assert len(changes) == (0 if interrupt else 1)
    if changes:
        assert changes[0].endswith(f"/{REQUEST_ID}/approve")
    assert len(model.sent) == 1
