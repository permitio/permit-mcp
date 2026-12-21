"""One MCP server per chat session, bound to the user the backend authenticated.

The backend verifies the user's JWT when the chat's websocket opens, then builds a server
whose tools all act as that user. Both sets of tools recheck the family member and role
on every call. The model talks to the server through an in-process MCP
client. Nothing the model sends, in a message or a tool argument, can change the user.
"""

import contextlib
from collections.abc import AsyncGenerator
from typing import Any

from mcp.client import Client
from mcp.server.context import CallNext, HandlerResult, ServerRequestContext
from mcp.server.mcpserver import Context, MCPServer
from mcp.types import CallToolResult, TextContent
from permit import Permit

from food_ordering.config import require_standard_mode
from food_ordering.db import Database, User
from food_ordering.tools import LIST_DISHES, ORDER_DISH, FoodTools
from permit_mcp import TOOL_NAMES, IdentityError, PermitTools, Settings

# What a child's session offers. Permit enforces who may review requests either way; leaving
# the reviewer tools out keeps the model from offering what a child cannot do.
CHILD_TOOLS = frozenset(
    {
        "list_resource_instances",
        "create_access_request",
        "create_operation_approval",
        LIST_DISHES,
        ORDER_DISH,
    }
)


async def _check_food_arguments(
    ctx: ServerRequestContext[Any], call_next: CallNext
) -> HandlerResult:
    """Reject unknown arguments before MCP can silently drop a supplied identity."""
    if ctx.method == "tools/call" and ctx.params:
        name = ctx.params.get("name")
        arguments = ctx.params.get("arguments")
        if name in (LIST_DISHES, ORDER_DISH) and isinstance(arguments, dict):
            allowed = {"restaurant", "dish"} if name == ORDER_DISH else {"restaurant"}
            if not arguments.keys() <= allowed:
                return CallToolResult(
                    content=[TextContent(type="text", text="Use only documented food arguments.")],
                    is_error=True,
                )
    return await call_next(ctx)


def build_server(
    settings: Settings, db: Database, permit: Permit, user: User
) -> tuple[MCPServer[Any], PermitTools]:
    """Build a server whose tools act as `user`.

    Returns:
        The server, and its Permit tools, whose HTTP session the caller closes with
        `aclose()` when the session ends.

    """
    require_standard_mode(settings)

    async def identity(_ctx: Context[Any, Any], /) -> str:
        # The tools available to this session depend on the role at sign-in.
        if await db.user(user.username) != user:
            msg = "The account or role changed. Please sign in again."
            raise IdentityError(msg)
        return user.username

    server: MCPServer[Any] = MCPServer(
        "food-ordering",
        instructions=(
            "Tools of a family food-ordering app. Every tool acts as the signed-in user; no "
            "tool takes a user argument."
        ),
    )
    server.middleware.append(_check_food_arguments)
    permit_tools = PermitTools(settings, identity)
    excluded = set() if user.role == "parent" else set(TOOL_NAMES) - CHILD_TOOLS
    permit_tools.register(server, exclude=excluded)
    FoodTools(db, permit, settings, identity, role=user.role).register(server)
    return server, permit_tools


@contextlib.asynccontextmanager
async def connect(
    settings: Settings, db: Database, permit: Permit, user: User
) -> AsyncGenerator[Client]:
    """Yield an in-process MCP client connected to a server bound to `user`."""
    server, permit_tools = build_server(settings, db, permit, user)
    try:
        async with Client(server) as client:
            yield client
    finally:
        await permit_tools.aclose()
