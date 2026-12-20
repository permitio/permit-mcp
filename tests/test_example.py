"""Test local example authentication and tool execution without external services."""

import asyncio
from importlib import import_module
from pathlib import Path
from types import ModuleType
from unittest.mock import AsyncMock

import pytest
from google.genai.types import FunctionCall
from mcp.types import CallToolResult, TextContent, Tool
from starlette.websockets import WebSocket


@pytest.fixture
def demo(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> ModuleType:
    directory = Path(__file__).parents[1] / "examples" / "food-ordering-system"
    monkeypatch.syspath_prepend(directory)
    monkeypatch.setenv("PYTHON_DOTENV_DISABLED", "1")
    module = import_module("utils")
    monkeypatch.setattr(module, "DB_NAME", str(tmp_path / "demo.db"))
    return module


def test_bound_user_and_role(demo: ModuleType) -> None:
    name = "create_access_request"
    tool = Tool(name=name, inputSchema={"properties": {"user_id": {}, "role": {}}})
    tools = demo.filter_tools_by_role([tool], "child")
    call = FunctionCall(name=name, args={"user_id": "someone-else", "role": "parent"})
    session = AsyncMock()
    session.call_tool.return_value = CallToolResult(content=[TextContent(type="text", text="ok")])
    endpoint = import_module("server")
    asyncio.run(endpoint.call_tool(session, tools, "alice", call))
    session.call_tool.assert_awaited_once_with(name, {"user_id": "alice", "role": "child-can-view"})
    with pytest.raises(ValueError, match="unavailable"):
        asyncio.run(
            endpoint.call_tool(session, tools, "alice", FunctionCall(name="deny_access_request"))
        )
    session.call_tool.assert_awaited_once()


def test_local_auth(demo: ModuleType, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("DEMO_PASSWORD", raising=False)
    with pytest.raises(ValueError, match="DEMO_PASSWORD"):
        asyncio.run(demo.init_db())
    monkeypatch.setenv("DEMO_PASSWORD", "local-fixture")
    client = AsyncMock()
    monkeypatch.setattr(demo, "create_permit_client", lambda: client)
    asyncio.run(demo.init_db())
    user = demo.get_user("jane")
    assert demo.verify_password("local-fixture", user["hashed_password"])
    assert not demo.verify_password("wrong", user["hashed_password"])
    token = demo.create_access_token("jane")
    socket = WebSocket(
        {
            "type": "websocket",
            "headers": [
                (b"authorization", f"Bearer {token}".encode()),
            ],
        },
        AsyncMock(),
        AsyncMock(),
    )
    assert demo.get_current_websocket_user(socket)["username"] == "jane"
    monkeypatch.setattr(demo, "SECRET_KEY", "different-process" * 2)
    assert demo.get_current_websocket_user(socket) is None
