"""Local demo data, Gemini tool declarations and user authentication."""

import os
import secrets
import sqlite3
from contextlib import closing
from copy import deepcopy
from datetime import datetime, timedelta, timezone
from pathlib import Path

import bcrypt
from dotenv import load_dotenv
from fastapi import WebSocket
from jose import JWTError, jwt
from mcp.types import Tool
from permit.api.models import ResourceInstanceCreate, RoleAssignmentCreate

# The example's settings must be loaded before the server configures TLS.
load_dotenv(Path(__file__).with_name(".env"))

from permit_mcp.server import create_permit_client  # noqa: E402

DB_NAME = os.getenv("DB_NAME", "food_ordering.db")
TENANT = os.getenv("TENANT", "default")
# The single-process demo invalidates its local login tokens on restart.
SECRET_KEY = secrets.token_urlsafe(32)
ALGORITHM = "HS256"
MAX_PASSWORD_BYTES = 72


async def init_db() -> None:
    """Populate a fresh database and synchronize its demo users with Permit."""
    with closing(sqlite3.connect(DB_NAME)) as conn, conn:
        password = os.getenv("DEMO_PASSWORD", "")
        if not password or len(password.encode()) > MAX_PASSWORD_BYTES:
            raise ValueError("Set DEMO_PASSWORD to a non-empty password of at most 72 bytes.")
        await _seed(conn, password)


async def _seed(conn: sqlite3.Connection, password: str) -> None:
    cursor = conn.cursor()

    # Create tables for users, restaurants, and dishes
    cursor.execute("""
    CREATE TABLE IF NOT EXISTS users (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        username TEXT UNIQUE,
        role TEXT,
        hashed_password TEXT
    )
    """)

    cursor.execute("""
    CREATE TABLE IF NOT EXISTS restaurants (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        name TEXT,
        allowed_for_children BOOLEAN
    )
    """)

    cursor.execute("""
    CREATE TABLE IF NOT EXISTS dishes (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        restaurant_id INTEGER,
        name TEXT,
        price REAL,
        FOREIGN KEY (restaurant_id) REFERENCES restaurants(id)
    )
    """)

    # Check if restaurants table is empty
    cursor.execute("SELECT COUNT(*) FROM restaurants")
    row = cursor.fetchone()

    if row[0] != 0:
        return
    # Populate the users table with hashed passwords
    users_data = [
        ("joe", "parent", hash_password(password)),
        ("jane", "parent", hash_password(password)),
        ("henry", "child", hash_password(password)),
        ("rose", "child", hash_password(password)),
    ]
    cursor.executemany(
        "INSERT OR IGNORE INTO users (username, role, hashed_password) VALUES (?, ?, ?)", users_data
    )

    # Populate the restaurants table
    restaurants_data = [
        ("Pizza Palace", True),
        ("Burger Bonanza", True),
        ("Fancy French", False),
        ("Sushi World", False),
    ]
    cursor.executemany(
        "INSERT OR IGNORE INTO restaurants (name, allowed_for_children) VALUES (?, ?)",
        restaurants_data,
    )

    # Retrieve the restaurants with their IDs
    cursor.execute("SELECT id, name, allowed_for_children FROM restaurants")
    restaurants = cursor.fetchall()

    # Populate the dishes table based on restaurant names
    dishes_data = []
    for restaurant_id, restaurant_name, _allowed in restaurants:
        if restaurant_name == "Pizza Palace":
            dishes_data.extend(
                [
                    (restaurant_id, "Cheese Pizza", 8.99),
                    (restaurant_id, "Pepperoni Pizza", 10.99),
                    (restaurant_id, "Veggie Pizza", 9.49),
                ]
            )
        elif restaurant_name == "Burger Bonanza":
            dishes_data.extend(
                [
                    (restaurant_id, "Classic Burger", 7.99),
                    (restaurant_id, "Deluxe Burger", 12.99),
                    (restaurant_id, "Fries", 3.49),
                ]
            )
        elif restaurant_name == "Fancy French":
            dishes_data.extend(
                [
                    (restaurant_id, "Escargot", 15.99),
                    (restaurant_id, "Foie Gras", 19.99),
                    (restaurant_id, "Truffle Pasta", 18.49),
                ]
            )
        elif restaurant_name == "Sushi World":
            dishes_data.extend(
                [
                    (restaurant_id, "California Roll", 6.99),
                    (restaurant_id, "Sushi Platter", 22.99),
                    (restaurant_id, "Tempura", 9.99),
                ]
            )

    cursor.executemany(
        "INSERT OR IGNORE INTO dishes (restaurant_id, name, price) VALUES (?, ?, ?)", dishes_data
    )

    permit = create_permit_client()
    for restaurant_id, restaurant_name, allowed in restaurants:
        await permit.api.resource_instances.create(
            ResourceInstanceCreate(
                resource="restaurants",
                key=str(restaurant_id),
                tenant=TENANT,
                attributes={"name": restaurant_name, "allowed_for_children": bool(allowed)},
            )
        )

    for user_id, username, role in conn.execute("SELECT id, username, role FROM users").fetchall():
        await permit.api.users.sync({"key": str(user_id), "first_name": username})
        roles = ["parent", "_Reviewer_"] if role == "parent" else ["child-can-view"]
        for assigned_role in roles:
            await permit.api.role_assignments.bulk_assign(
                [
                    RoleAssignmentCreate(
                        user=str(user_id),
                        role=assigned_role,
                        tenant=TENANT,
                        resource_instance=f"restaurants:{restaurant_id}",
                    )
                    for restaurant_id, _, allowed in restaurants
                    if role == "parent" or allowed
                ]
            )


def filter_tools_by_role(tools: list[Tool], role: str) -> list[Tool]:
    """Limit child accounts to browsing, ordering and making requests."""
    allowed = {
        "list_resource_instances",
        "create_operation_approval",
        "create_access_request",
        "list_dishes",
        "order_dish",
    }
    if role == "parent":
        return tools
    if role == "child":
        return [tool for tool in tools if tool.name in allowed]
    return []


def convert_mcp_tools_to_gemini(tools: list[Tool]) -> list[dict[str, object]]:
    """Adapt optional MCP arguments to the schema accepted by Gemini."""
    declarations: list[dict[str, object]] = []
    for tool in tools:
        schema = deepcopy(tool.inputSchema)
        for name, field in schema.get("properties", {}).items():
            if "default" in field:
                del field["default"]
                field.setdefault("description", f"Optional parameter {name}.")
            choices = {item.get("type") for item in field.get("anyOf", [])}
            for kind in ("string", "integer"):
                if kind in choices:
                    del field["anyOf"]
                    field["type"] = kind
                    break
        declarations.append(
            {
                "name": tool.name,
                "description": tool.description or tool.name,
                "parameters": schema,
            }
        )
    return declarations


def hash_password(password: str) -> bytes:
    """Salt a local demo password."""
    return bcrypt.hashpw(password.encode(), bcrypt.gensalt())


def verify_password(plain_password: str, hashed_password: bytes) -> bool:
    """Check the local password supplied at login."""
    try:
        return bcrypt.checkpw(plain_password.encode(), hashed_password)
    except ValueError:
        # bcrypt rejects passwords over 72 bytes.
        return False


def get_user(username: str) -> sqlite3.Row | None:
    """Look up the local user by username."""
    with closing(sqlite3.connect(DB_NAME)) as conn:
        conn.row_factory = sqlite3.Row
        row = conn.execute("SELECT * FROM users WHERE username = ?", (username,)).fetchone()
        return row if isinstance(row, sqlite3.Row) else None


def create_access_token(username: str) -> str:
    """Issue a short-lived token for the local chat session."""
    expires = datetime.now(timezone.utc) + timedelta(minutes=30)
    return str(jwt.encode({"sub": username, "exp": expires}, SECRET_KEY, algorithm=ALGORITHM))


def get_current_websocket_user(websocket: WebSocket) -> sqlite3.Row | None:
    """Resolve the signed bearer token against the local user database."""
    scheme, _, token = websocket.headers.get("authorization", "").partition(" ")
    if scheme.lower() != "bearer" or not token:
        return None
    try:
        payload = jwt.decode(token, SECRET_KEY, algorithms=[ALGORITHM])
    except JWTError:
        return None
    username = payload.get("sub")
    return get_user(username) if isinstance(username, str) else None
