"""Fixtures: a temporary database, and a local stand-in for the Permit API and PDP.

The stand-in is the HTTP boundary that both the Permit MCP tools and the Permit SDK talk
to. It answers as Permit does (the SDK parses its answers into Permit's models) and records
every request, so a test reads which Permit user each request acted as from the wire.
"""

from __future__ import annotations

import asyncio
import datetime as dt
import json
import re
import shutil
from typing import TYPE_CHECKING, Any
from urllib.parse import unquote
from uuid import NAMESPACE_URL, uuid5

import pytest
from food_ordering.config import permit_sdk
from food_ordering.db import Database
from pytest_httpserver import HTTPServer
from werkzeug import Request, Response

from permit_mcp import Settings

if TYPE_CHECKING:
    from collections.abc import AsyncIterator, Iterator
    from pathlib import Path

    from permit import Permit

API_KEY = "offline-example-key"
ORGANIZATION = "00000000-0000-4000-8000-0000000000a1"
PROJECT = "00000000-0000-4000-8000-0000000000b2"
ENVIRONMENT = "00000000-0000-4000-8000-0000000000c3"
SCOPE = {"organization_id": ORGANIZATION, "project_id": PROJECT, "environment_id": ENVIRONMENT}
FACTS = f"/v2/facts/{PROJECT}/{ENVIRONMENT}"
ELEMENT_TOKEN = "element_token_EXAMPLETESTS"  # noqa: S105 - a fake value the stand-in serves
REQUEST_ID = "00000000-0000-4000-8000-000000000001"
TENANT_ID = "00000000-0000-4000-8000-000000000010"
RESOURCE_ID = "00000000-0000-4000-8000-000000000011"
ELEMENTS = {
    "restaurant-requests": ("user_management", "00000000-0000-4000-8000-000000000012"),
    "dish-requests": ("approval_management", "00000000-0000-4000-8000-000000000013"),
}
RESOURCE = "restaurants"
TENANT = "default"

ENV_VARIABLES = (
    "PERMIT_API_KEY",
    "PERMIT_DISCOVERY_API_KEY",
    "PERMIT_RESOURCE",
    "PERMIT_MCP_MODE",
    "PERMIT_TENANT",
    "PERMIT_API_URL",
    "PERMIT_PDP_URL",
    "PERMIT_ACCESS_REQUEST_ELEMENT",
    "PERMIT_OPERATION_APPROVAL_ELEMENT",
    "PERMIT_MCP_USER",
    "FOOD_ORDERING_JWT_SECRET",
    "FOOD_ORDERING_DB",
    "GEMINI_API_KEY",
    "GEMINI_MODEL",
    "GOOGLE_API_KEY",
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "NO_PROXY",
    "http_proxy",
    "https_proxy",
    "all_proxy",
    "no_proxy",
    "NETRC",
)

# A role assignment: user, role, resource instance ("restaurants:pizza-palace").
Assignment = tuple[str, str, str]


@pytest.fixture(autouse=True)
def clean_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    """Keep the developer's own configuration, keys and proxies out of every test."""
    for name in ENV_VARIABLES:
        monkeypatch.delenv(name, raising=False)


class FakePermit:
    """The Permit API and PDP.

    The API keeps resource instances, users and role assignments, and answers a duplicate
    with 409 and a missing role assignment with 404, as Permit does. The PDP allows exactly
    what `grants` lists; it is kept apart from the role assignments because Permit's PDP
    can still answer from before a change for a moment.
    """

    def __init__(self, api: HTTPServer, pdp: HTTPServer) -> None:
        self.api = api
        self.pdp = pdp
        self.grants: set[tuple[str, str, str]] = set()
        self.instances: dict[str, dict[str, object]] = {}
        self.users: dict[str, dict[str, object]] = {}
        self.roles: set[Assignment] = set()
        for server in (api, pdp):
            server.clear()
        api.expect_request(re.compile(".*")).respond_with_handler(self._answer_api)
        pdp.expect_request("/allowed", method="POST").respond_with_handler(self._answer_pdp)

    def grant(self, user: str, action: str, restaurant: str) -> None:
        """Make the PDP allow `user` to perform `action` on a restaurant."""
        self.grants.add((user, action, restaurant))

    def assign(self, user: str, role: str, restaurant: str) -> None:
        """Assign a role on a restaurant, as Permit's API holds it."""
        self.roles.add((user, role, f"{RESOURCE}:{restaurant}"))

    @property
    def settings(self) -> Settings:
        return Settings(
            api_key=API_KEY,
            resource=RESOURCE,
            api_url=self.api.url_for("").rstrip("/"),
            pdp_url=self.pdp.url_for("").rstrip("/"),
            access_request_element="restaurant-requests",
            operation_approval_element="dish-requests",
        )

    def requests(self) -> list[Request]:
        """Every request the API and the PDP received, the API's first."""
        return [request for request, _ in [*self.api.log, *self.pdp.log]]

    def wire_text(self) -> str:
        """Every request's path, query and body, for checking what never crossed the wire."""
        return "\n".join(
            f"{request.method} {unquote(request.full_path)} {request.get_data(as_text=True)}"
            for request in self.requests()
        )

    def acting_users(self) -> set[str]:
        """The Permit users the requests named, in a path or a body."""
        users: set[str] = set()
        for request in self.requests():
            segments = unquote(request.path).split("/")
            for index, segment in enumerate(segments[:-1]):
                if segment in {"user", "users"}:
                    users.add(segments[index + 1])
            body = request.get_json(silent=True)
            if isinstance(body, dict):
                if isinstance(body.get("user"), dict):
                    users.add(body["user"]["key"])
                if isinstance(body.get("user_id"), str):
                    users.add(body["user_id"])
        return users

    def _answer_api(self, request: Request) -> Response:
        route = (request.method, request.path)
        if route == ("GET", "/v2/api-key/scope"):
            return _json(SCOPE)
        if route == ("POST", "/v2/auth/elements_login_as"):
            return _json({"element_bearer_token": ELEMENT_TOKEN, "error": None})
        if request.path.startswith(f"{FACTS}/"):
            return self._answer_facts(request, request.path.removeprefix(f"{FACTS}/"))
        return _request_answer(request)

    # One return per route Permit serves; the stand-in answers like each of them.
    def _answer_facts(self, request: Request, path: str) -> Response:  # noqa: PLR0911
        body: Any = request.get_json() if request.is_json and request.data else {}
        match (request.method, path.split("/")):
            case ("GET", ["resource_instances"]):
                return _json([_instance(key, attrs) for key, attrs in self.instances.items()])
            case ("POST", ["resource_instances"]):
                if body["key"] in self.instances:
                    return _error(409, "DUPLICATE_ENTITY")
                self.instances[body["key"]] = body.get("attributes", {})
                return _json(_instance(body["key"], self.instances[body["key"]]))
            case ("GET" | "PATCH", ["resource_instances", identity]):
                return self._answer_instance(request, identity)
            case ("PUT", ["users", key]):
                self.users[key] = body
                return _json(_user(key))
            case ("POST", ["role_assignments", "bulk"]):
                wanted = {(item["user"], item["role"], item["resource_instance"]) for item in body}
                created = wanted - self.roles
                self.roles |= created
                return _json({"assignments_created": len(created)})
            case ("DELETE", ["users", user, "roles"]):
                assignment = (user, body["role"], body["resource_instance"])
                if assignment not in self.roles:
                    return _error(404, "NOT_FOUND")
                self.roles.remove(assignment)
                return Response(status=204)
            case _:
                return _request_answer(request)

    def _answer_instance(self, request: Request, identity: str) -> Response:
        for key in self.instances:
            if identity in (f"{RESOURCE}:{key}", instance_id(key)):
                if request.method == "PATCH":
                    self.instances[key] = request.get_json()["attributes"]
                return _json(_instance(key, self.instances[key]))
        return _error(404, "NOT_FOUND")

    def _answer_pdp(self, request: Request) -> Response:
        body = request.get_json()
        asked = (body["user"]["key"], body["action"], body["resource"].get("key", ""))
        return _json({"allow": asked in self.grants})


def _request_answer(request: Request) -> Response:
    """An access request or operation approval endpoint: a page, or the request."""
    if request.method == "GET":
        return _get_request(request.path)
    if request.method == "POST":
        match request.path.split("/"):
            case [*_, "access_requests", key, "user", _, "tenant", _]:
                return _pending_request(key)
            case [*_, "config", key, "operation_approval"]:
                return _pending_request(key)
            case _:
                return _error(404, "NOT_FOUND")
    if request.method == "PUT":
        states = {"approve": "approved", "deny": "denied", "cancel": "canceled"}
        return _json({"id": REQUEST_ID, "status": states[request.path.rsplit("/", 1)[-1]]})
    return _error(404, "NOT_FOUND")


def _get_request(path: str) -> Response:
    if path == f"{FACTS}/tenants/{TENANT}":
        return _json({**SCOPE, "key": TENANT, "id": TENANT_ID})
    if path == f"/v2/schema/{PROJECT}/{ENVIRONMENT}/resources/{RESOURCE}":
        return _json({**SCOPE, "key": RESOURCE, "id": RESOURCE_ID})
    for key, (kind, element_id) in ELEMENTS.items():
        base = f"/v2/elements/{PROJECT}/{ENVIRONMENT}/config/{key}"
        if path == base:
            return _json(
                {
                    **SCOPE,
                    "id": element_id,
                    "key": key,
                    "elements_type": kind,
                    "is_active": True,
                    "settings": {"configureType": "REBAC", "resourceTypeSelected": RESOURCE_ID},
                }
            )
        access = kind == "user_management"
        collection = "access_requests" if access else "operation_approval"
        if path == f"{base}/{collection}/{REQUEST_ID}":
            return _pending_request(key)
    return _json({"data": [], "total_count": 0, "page_count": 0})


def _pending_request(key: str) -> Response:
    kind, element_id = ELEMENTS[key]
    return _json(
        {
            **SCOPE,
            "id": REQUEST_ID,
            "status": "pending",
            "type": "access_request" if kind == "user_management" else "operation_approval",
            "access_request_details": {
                "resource": RESOURCE_ID,
                "tenant": TENANT_ID,
                "element_config_id": element_id,
            },
        }
    )


def _ids() -> dict[str, str]:
    now = dt.datetime.now(dt.UTC).isoformat()
    return {
        "id": REQUEST_ID,
        "organization_id": ORGANIZATION,
        "project_id": PROJECT,
        "environment_id": ENVIRONMENT,
        "created_at": now,
        "updated_at": now,
    }


def instance_id(key: str) -> str:
    return str(uuid5(NAMESPACE_URL, f"{FACTS}/resource_instances/{RESOURCE}:{key}"))


def _instance(key: str, attributes: dict[str, object]) -> dict[str, object]:
    return {
        **_ids(),
        "id": instance_id(key),
        "key": key,
        "tenant": TENANT,
        "resource": RESOURCE,
        "resource_id": RESOURCE_ID,
        "tenant_id": TENANT_ID,
        "attributes": attributes,
    }


def _user(key: str) -> dict[str, object]:
    return {**_ids(), "key": key}


def _error(status: int, code: str) -> Response:
    return _json(
        {"id": REQUEST_ID, "title": code.replace("_", " ").title(), "error_code": code},
        status=status,
    )


def _json(payload: object, *, status: int = 200) -> Response:
    return Response(json.dumps(payload), status=status, content_type="application/json")


def _serve() -> Iterator[HTTPServer]:
    server = HTTPServer(host="127.0.0.1", port=0, threaded=True)
    server.start()
    yield server
    server.clear()
    server.stop()


@pytest.fixture(scope="session")
def api_server() -> Iterator[HTTPServer]:
    yield from _serve()


@pytest.fixture(scope="session")
def pdp_server() -> Iterator[HTTPServer]:
    yield from _serve()


@pytest.fixture
def gemini() -> Iterator[HTTPServer]:
    yield from _serve()


@pytest.fixture
def permit(api_server: HTTPServer, pdp_server: HTTPServer) -> FakePermit:
    return FakePermit(api_server, pdp_server)


@pytest.fixture
async def permit_client(permit: FakePermit) -> AsyncIterator[Permit]:
    """The Permit SDK, talking to the stand-in."""
    async with permit_sdk(permit.settings) as client:
        yield client


@pytest.fixture(scope="session")
def template_db(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """A database with the demo data, built once: bcrypt makes building it slow."""
    path = tmp_path_factory.mktemp("template") / "food_ordering.db"
    asyncio.run(Database(path).init())
    return path


@pytest.fixture
def db_path(template_db: Path, tmp_path: Path) -> Path:
    path = tmp_path / "food_ordering.db"
    shutil.copyfile(template_db, path)
    return path


@pytest.fixture
def db(db_path: Path) -> Database:
    return Database(db_path)
