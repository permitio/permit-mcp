"""The backend: sign-in, and a chat websocket whose MCP tools act as the signed-in user.

`POST /token` checks a username and password and returns a JWT whose subject is the user's
Permit user key. `/ws/chat` verifies that JWT before it accepts the connection, gives the
session an MCP server bound to that user (`food_ordering.session`), and closes the
connection when the JWT expires.
"""

import argparse
import asyncio
import contextlib
import datetime as dt
import sys
from collections.abc import AsyncGenerator, Sequence
from typing import Annotated, Literal

import httpx
import uvicorn
from fastapi import FastAPI, HTTPException, Request, WebSocket, WebSocketDisconnect, status
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from google.genai import errors as genai_errors
from pydantic import BaseModel, Field, ValidationError

import permit_mcp
from food_ordering import session
from food_ordering.auth import issue_token, verify_token
from food_ordering.chat import (
    Chat,
    ChatError,
    ChatModel,
    GeminiChatModel,
    gemini_client,
    gemini_tools,
)
from food_ordering.config import Config, ConfigError, permit_sdk
from food_ordering.db import Database

CONFIG_ERROR_EXIT_CODE = 2
GEMINI_TIMEOUT_SECONDS = 120


class Credentials(BaseModel):
    """A sign-in request."""

    username: Annotated[str, Field(min_length=1)]
    password: Annotated[str, Field(min_length=1)]


class Token(BaseModel):
    """A signed-in user's bearer token."""

    access_token: str
    token_type: Literal["bearer"] = "bearer"  # noqa: S105 - the OAuth 2 token type, not a secret


class ChatMessage(BaseModel):
    """A message the user sends on the chat websocket."""

    message: Annotated[str, Field(min_length=1, max_length=4096)]


def create_app(config: Config, model: ChatModel | None = None) -> FastAPI:
    """Build the backend.

    Args:
        config: The validated configuration.
        model: An injected model for local tests. The server uses Gemini by default.

    Returns:
        The app. Its lifespan creates the database.

    """
    db = Database(config.db_path)
    permit = permit_sdk(config.permit)

    @contextlib.asynccontextmanager
    async def lifespan(_app: FastAPI) -> AsyncGenerator[dict[str, ChatModel]]:
        async with permit:
            await db.init()
            if model is not None:
                yield {"model": model}
                return
            async with httpx.AsyncClient(timeout=GEMINI_TIMEOUT_SECONDS) as http:
                with gemini_client(config.gemini_api_key, http) as provider:
                    yield {"model": GeminiChatModel(provider, config.gemini_model)}

    app = FastAPI(title="Family food ordering", lifespan=lifespan)

    @app.exception_handler(RequestValidationError)
    async def invalid_credentials(_request: Request, _exc: RequestValidationError) -> JSONResponse:
        # FastAPI's default validation response can include the password.
        return JSONResponse(status_code=422, content={"detail": "Send a username and password."})

    @app.post("/token")
    async def sign_in(credentials: Credentials) -> Token:
        user = await db.authenticate(credentials.username, credentials.password)
        if user is None:
            raise HTTPException(
                status_code=status.HTTP_401_UNAUTHORIZED,
                detail="Incorrect username or password",
                headers={"WWW-Authenticate": "Bearer"},
            )
        return Token(access_token=issue_token(user.username, config.jwt_secret))

    @app.websocket("/ws/chat")
    async def chat(websocket: WebSocket) -> None:
        scheme, _, token = websocket.headers.get("authorization", "").partition(" ")
        claims = verify_token(token, config.jwt_secret) if scheme.lower() == "bearer" else None
        user = None if claims is None else await db.user(claims.subject)
        if claims is None or user is None:
            await websocket.close(code=status.WS_1008_POLICY_VIOLATION, reason="Not signed in")
            return
        await websocket.accept()
        async with session.connect(config.permit, db, permit, user) as client:
            listed = await client.list_tools()
            conversation = Chat(websocket.state.model, client, gemini_tools(listed.tools))
            remaining = claims.expires - dt.datetime.now(dt.UTC)
            try:
                async with asyncio.timeout(remaining.total_seconds()):
                    await _converse(websocket, conversation)
            except WebSocketDisconnect:
                return
            except TimeoutError:
                await websocket.close(
                    code=status.WS_1008_POLICY_VIOLATION, reason="Sign-in expired; sign in again"
                )

    return app


async def _converse(websocket: WebSocket, conversation: Chat) -> None:
    """Answer each message with the chat's events, then `done`, until the client leaves."""
    while True:
        frame = await websocket.receive()
        if frame["type"] == "websocket.disconnect":
            return
        try:
            received = ChatMessage.model_validate_json(frame.get("text") or "")
        except ValidationError:
            conversation.discard_pending()
            await websocket.send_json(
                {"type": "error", "content": 'Send {"message": "<text>"} (1-4096 characters).'}
            )
        else:
            try:
                async for event in conversation.send(received.message):
                    await websocket.send_json(event)
            except ChatError as exc:
                await websocket.send_json({"type": "error", "content": str(exc)})
            except (genai_errors.APIError, httpx.HTTPError, TimeoutError):
                await websocket.send_json(
                    {"type": "error", "content": "The model did not answer. Try again later."}
                )
        await websocket.send_json({"type": "done", "content": ""})


def main(argv: Sequence[str] | None = None) -> None:
    """Run the backend: the `food-ordering-server` command.

    Exits with status 2, before listening, when the configuration is missing or invalid,
    such as when FOOD_ORDERING_JWT_SECRET is unset.
    """
    parser = argparse.ArgumentParser(description="Run the family food-ordering backend.")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8000)
    args = parser.parse_args(argv)
    try:
        config = Config.from_env()
    except (ConfigError, permit_mcp.ConfigError) as exc:
        sys.stderr.write(f"food-ordering-server: configuration error: {exc}\n")
        sys.exit(CONFIG_ERROR_EXIT_CODE)
    uvicorn.run(create_app(config), host=args.host, port=args.port)
