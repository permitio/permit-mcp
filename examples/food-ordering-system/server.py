"""Serve the local food-ordering demo on FastAPI."""

import os
import sys
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from typing import Annotated

from fastapi import Depends, FastAPI, HTTPException, WebSocket, WebSocketDisconnect, status
from fastapi.security import OAuth2PasswordRequestForm
from google import genai
from google.genai import types
from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client
from mcp.types import TextContent, Tool

from utils import (
    DB_NAME,
    convert_mcp_tools_to_gemini,
    create_access_token,
    filter_tools_by_role,
    get_current_websocket_user,
    get_user,
    init_db,
    verify_password,
)


@asynccontextmanager
async def lifespan(_app: FastAPI) -> AsyncGenerator[None, None]:
    """Seed the local database before accepting requests."""
    await init_db()
    yield


app = FastAPI(lifespan=lifespan)


@app.post("/token")
async def login_for_access_token(
    form_data: Annotated[OAuth2PasswordRequestForm, Depends()],
) -> dict[str, str]:
    """Authenticate a local user and issue a chat token."""
    user = get_user(form_data.username)
    if user is None or not verify_password(form_data.password, user["hashed_password"]):
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="Incorrect username or password",
            headers={"WWW-Authenticate": "Bearer"},
        )
    return {"access_token": create_access_token(form_data.username), "token_type": "bearer"}


async def call_tool(
    session: ClientSession,
    tools: list[Tool],
    user_id: str,
    call: types.FunctionCall,
) -> types.Part:
    """Limit model calls to this user's tools and bind the authenticated user ID."""
    tool = next((tool for tool in tools if tool.name == call.name), None)
    if tool is None:
        raise ValueError("The requested tool is unavailable.")
    args = dict(call.args or {})
    if "user_id" in tool.inputSchema["properties"]:
        args["user_id"] = user_id
    if tool.name == "create_access_request":
        args["role"] = "child-can-view"
    result = await session.call_tool(tool.name, args)
    text = [part.text for part in result.content if isinstance(part, TextContent)]
    return types.Part.from_function_response(
        name=tool.name,
        response={"error": "Tool failed"} if result.isError else {"content": text},
    )


async def chat(websocket: WebSocket, session: ClientSession, user_id: str, role: str) -> None:
    """Process messages for a single chat with an authenticated user."""
    tools = filter_tools_by_role((await session.list_tools()).tools, role)
    config = types.GenerateContentConfig(
        tools=[
            types.Tool(
                function_declarations=[
                    types.FunctionDeclaration.model_validate(item)
                    for item in convert_mcp_tools_to_gemini(tools)
                ]
            )
        ],
        system_instruction=(
            f"The current user is {user_id}, a {role}. Start by listing the restaurants "
            "with list_resource_instances. Use their IDs for resource_instance. "
            "Ask the user for a reason before requesting access or approval. "
            "The only assignable role is child-can-view."
        ),
    )
    async with genai.Client(api_key=os.environ["GEMINI_API_KEY"]).aio as client:
        conversation = client.chats.create(model=os.environ["GEMINI_MODEL"], config=config)
        while True:
            data = await websocket.receive_json()
            response = await conversation.send_message(data["message"])
            while calls := (response.function_calls or []):
                await websocket.send_json({"type": "status", "content": "Calling tools..."})
                results = [await call_tool(session, tools, user_id, call) for call in calls]
                response = await conversation.send_message(results)
            await websocket.send_json({"type": "text", "content": response.text})
            await websocket.send_json({"type": "history_update", "content": []})


@app.websocket("/ws/chat")
async def websocket_chat(websocket: WebSocket) -> None:
    """Open one local MCP session per authenticated WebSocket."""
    user = get_current_websocket_user(websocket)
    if user is None or user["role"] not in {"parent", "child"}:
        await websocket.close(code=status.WS_1008_POLICY_VIOLATION, reason="Not authenticated")
        return
    await websocket.accept()
    params = StdioServerParameters(command=sys.executable, args=["food_ordering_mcp.py", DB_NAME])
    try:
        async with (
            stdio_client(params) as (reader, writer),
            ClientSession(reader, writer) as session,
        ):
            await session.initialize()
            try:
                await chat(websocket, session, str(user["id"]), user["role"])
            except WebSocketDisconnect:
                return
    except Exception:  # noqa: BLE001 - Do not send provider errors or arguments to the client.
        await websocket.close(code=status.WS_1011_INTERNAL_ERROR, reason="Chat session failed")
