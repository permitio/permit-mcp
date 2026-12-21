"""Read-only catalog operations for an explicitly configured, trusted operator."""

from dataclasses import dataclass
from typing import Any, Literal, TypedDict
from uuid import UUID

from permit_mcp._log import scrub
from permit_mcp.discovery_data import page_items, project_item
from permit_mcp.permit_api import PermitApi, PermitApiError

CatalogKind = Literal[
    "projects", "environments", "tenants", "resources", "roles", "resource_instances"
]
ObjectKind = Literal["user", "tenant", "role"]

_OPERATION = "read the Permit catalog"
_MISMATCH = "Permit returned data outside the requested scope."
_OBJECTS = {"user": ("facts", "users"), "tenant": ("facts", "tenants"), "role": ("schema", "roles")}


class ScopeResult(TypedDict):
    """The API key's fixed IDs. A null value requires a selection for deeper reads."""

    organization_id: str
    project_id: str | None
    environment_id: str | None


class ObjectResult(TypedDict):
    """One user, tenant or role with only its discovery fields."""

    item: dict[str, Any]


class CatalogPage(TypedDict):
    """One page per source. A full source may have another page, even after filtering."""

    items: list[dict[str, Any]]
    page: int
    per_page: int
    may_have_more: bool


def _invalid(detail: str) -> PermitApiError:
    return PermitApiError(_OPERATION, None, detail)


def _uuid(value: str) -> UUID | None:
    try:
        parsed = UUID(value)
    except ValueError:
        return None
    return parsed if value.lower() in (parsed.hex, str(parsed)) else None


def _id(value: object) -> str:
    if isinstance(value, str) and _uuid(value) is not None and scrub(value) == value:
        return value
    msg = "Permit returned an invalid scope ID."
    raise _invalid(msg)


def _matches(selector: str, key: object, identifier: str) -> bool:
    return selector == key or _uuid(selector) == UUID(identifier)


def _validate(*values: str | None) -> None:
    for value in values:
        if value is not None and (
            not value.isprintable()
            or not value.strip()
            or value.strip() != value
            or value in {".", ".."}
            or any(c in value for c in "/\\%?#")
        ):
            msg = "Use a nonempty key or ID without path or URL delimiters."
            raise _invalid(msg)


def _select(field: str, supplied: str | None, fixed: str | None) -> str:
    if fixed is not None:
        if supplied is not None and _uuid(supplied) != UUID(fixed):
            msg = f"Omit {field} or use the ID fixed by the API key."
            raise _invalid(msg)
        return fixed
    if supplied is None:
        msg = f"Specify {field} by key or ID for this API key."
        raise _invalid(msg)
    return supplied


@dataclass(frozen=True)
class _Scope:
    organization: str
    project: str | None
    environment: str | None

    def check(self, record: object, kind: str, path: tuple[str, ...]) -> dict[str, Any]:
        if not isinstance(record, dict):
            raise _invalid(_MISMATCH)
        _match_id(record.get("organization_id"), self.organization)
        if kind == "projects":
            _match_id(record.get("id"), self.project)
            return record
        _match_id(record.get("project_id"), path[1])
        if kind == "environments":
            _match_id(record.get("id"), self.environment)
        else:
            _match_id(record.get("environment_id"), path[2])
        return record


def _match_id(actual: object, selected: str | None) -> None:
    identifier = _id(actual)
    if selected is not None and UUID(identifier) != UUID(selected):
        raise _invalid(_MISMATCH)


def _filters(**filters: str | None) -> dict[str, str]:
    params = {key: value for key, value in filters.items() if value is not None}
    for value in params.values():
        if not value.isprintable() or not value.strip():
            msg = "Use a nonempty filter without control characters."
            raise _invalid(msg)
    return params


def _check_row(record: dict[str, Any], filters: dict[str, str], resolved: dict[str, UUID]) -> None:
    for name, selector in filters.items():
        selected_id = _uuid(selector)
        if selected_id is None:
            if selector != record.get(name):
                raise _invalid(_MISMATCH)
            continue
        # A UUID-shaped key can also be a different object's ID. Never mix both
        # interpretations of one filter on the same page.
        identifier = UUID(_id(record.get(f"{name}_id")))
        if selector != record.get(name) and identifier != selected_id:
            raise _invalid(_MISMATCH)
        if resolved.setdefault(name, identifier) != identifier:
            raise _invalid(_MISMATCH)


@dataclass(frozen=True)
class _Page:
    page: int
    per_page: int

    def result(self, items: list[dict[str, Any]], *, more: bool) -> CatalogPage:
        return {
            "items": items,
            "page": self.page,
            "per_page": self.per_page,
            "may_have_more": more,
        }


class Discovery:
    """GET-only operations. Each call resolves its own scope and shares no selection state."""

    def __init__(self, api: PermitApi, *, require_environment: bool) -> None:
        self._api = api
        self._require_environment = require_environment

    async def _scope(self) -> _Scope:
        data = await self._api.discovery_get("api-key", "scope")
        if not isinstance(data, dict) or not data.keys() >= {
            "organization_id",
            "project_id",
            "environment_id",
        }:
            msg = "Permit returned an incomplete API key scope."
            raise _invalid(msg)
        project, environment = data["project_id"], data["environment_id"]
        if self._require_environment and environment is None:
            msg = (
                "Mixed mode requires an environment-level PERMIT_API_KEY. "
                "For broader reads, supply a separate PERMIT_DISCOVERY_API_KEY."
            )
            raise _invalid(msg)
        if environment is not None and project is None:
            msg = "An environment must belong to a project."
            raise _invalid(msg)
        return _Scope(
            _id(data["organization_id"]),
            _id(project) if project is not None else None,
            _id(environment) if environment is not None else None,
        )

    async def scope(self) -> ScopeResult:
        """Return only the key's hierarchy IDs, including nulls at unbound levels."""
        scope = await self._scope()
        return {
            "organization_id": scope.organization,
            "project_id": scope.project,
            "environment_id": scope.environment,
        }

    async def _resolve(self, scope: _Scope, path: tuple[str, ...], selector: str) -> str:
        # Even UUID-shaped selectors may be keys. Pin all child reads to the returned ID.
        kind = "projects" if path == ("projects",) else "environments"
        record = scope.check(await self._api.discovery_get(*path, selector), kind, path)
        identifier = _id(record.get("id"))
        if not _matches(selector, record.get("key"), identifier):
            raise _invalid(_MISMATCH)
        return identifier

    async def _project(self, scope: _Scope, project: str | None) -> str:
        selector = _select("project", project, scope.project)
        return scope.project or await self._resolve(scope, ("projects",), selector)

    async def _select_environment(
        self, scope: _Scope, project: str | None, environment: str | None
    ) -> tuple[str, str]:
        selector = _select("environment", environment, scope.environment)
        project_id = await self._project(scope, project)
        environment_id = scope.environment or await self._resolve(
            scope, ("projects", project_id, "envs"), selector
        )
        return project_id, environment_id

    async def lookup(
        self,
        *,
        kind: ObjectKind,
        key: str,
        project: str | None = None,
        environment: str | None = None,
    ) -> ObjectResult:
        """Read one user, tenant or role by key or ID."""
        _validate(key, project, environment)
        scope = await self._scope()
        api, collection = _OBJECTS[kind]
        selected = await self._select_environment(scope, project, environment)
        path = (api, *selected, collection, key)
        record = await self._api.discovery_get(*path)
        scope.check(record, collection, path)
        item = project_item(collection, record)
        if item is None or not _matches(key, item["key"], _id(item["id"])):
            msg = "Permit returned a different object."
            raise _invalid(msg)
        return {"item": item}

    async def assignments(  # noqa: PLR0913 - keyword-only MCP filters
        self,
        *,
        project: str | None = None,
        environment: str | None = None,
        tenant: str | None = None,
        user: str | None = None,
        role: str | None = None,
        page: int = 1,
        per_page: int = 30,
    ) -> CatalogPage:
        """List role grants, optionally filtering by target user, role and tenant."""
        _validate(project, environment)
        filters = _filters(user=user, tenant=tenant, role=role)
        scope = await self._scope()
        selected = await self._select_environment(scope, project, environment)
        path = ("facts", *selected, "role_assignments")
        return await self._list(
            scope,
            path,
            _Page(page, per_page),
            filters=filters,
        )

    async def catalog(  # noqa: PLR0913 - keyword-only MCP filters
        self,
        *,
        kind: CatalogKind,
        project: str | None = None,
        environment: str | None = None,
        tenant: str | None = None,
        resource: str | None = None,
        key_contains: str | None = None,
        page: int = 1,
        per_page: int = 30,
    ) -> CatalogPage:
        """Read one catalog page, rejecting filters that would silently broaden a query."""
        _validate(project, environment, resource if kind == "roles" else None)
        _check_filters(
            kind,
            project=project,
            environment=environment,
            resource=resource,
            tenant=tenant,
            key_contains=key_contains,
        )
        filters = _filters(tenant=tenant, resource=resource) if kind == "resource_instances" else {}
        scope = await self._scope()
        paging = _Page(page, per_page)
        if kind == "projects":
            return await self._hierarchy(scope, ("projects",), paging, scope.project)
        if kind == "environments":
            path = ("projects", await self._project(scope, project), "envs")
            return await self._hierarchy(scope, path, paging, scope.environment)
        api = "schema" if kind in {"resources", "roles"} else "facts"
        selected = await self._select_environment(scope, project, environment)
        resource_id = None
        if kind == "roles" and resource is not None and _uuid(resource) is not None:
            resource, resource_id = await self._resolve_resource(scope, selected, resource)
        return await self._list(
            scope,
            (api, *selected, kind),
            paging,
            filters=filters,
            key_contains=key_contains,
            role_resource=resource if kind == "roles" else None,
            resource_id=resource_id,
        )

    async def _resolve_resource(
        self, scope: _Scope, selected: tuple[str, str], selector: str
    ) -> tuple[str, str]:
        # Top-level permissions use the resource key even when the caller supplies an ID.
        path = ("schema", *selected, "resources", selector)
        record = scope.check(await self._api.discovery_get(*path), "resources", path)
        key = record.get("key")
        if not isinstance(key, str) or scrub(key) != key:
            raise _invalid(_MISMATCH)
        _validate(key)
        identifier = _id(record.get("id"))
        if not _matches(selector, key, identifier):
            raise _invalid(_MISMATCH)
        return key, identifier

    async def _hierarchy(
        self, scope: _Scope, path: tuple[str, ...], paging: _Page, fixed: str | None
    ) -> CatalogPage:
        if fixed is None:
            return await self._list(scope, path, paging)
        if paging.page > 1:
            return paging.result([], more=False)
        kind = "projects" if path == ("projects",) else "environments"
        record = await self._api.discovery_get(*path, fixed)
        scope.check(record, kind, path)
        item = project_item(kind, record)
        if item is None:
            raise _invalid(_MISMATCH)
        return paging.result([item], more=False)

    async def _list(  # noqa: PLR0913 - independent filters on a page
        self,
        scope: _Scope,
        path: tuple[str, ...],
        paging: _Page,
        *,
        filters: dict[str, str] | None = None,
        key_contains: str | None = None,
        role_resource: str | None = None,
        resource_id: str | None = None,
    ) -> CatalogPage:
        filters = filters or {}
        params: dict[str, str | int] = {"page": paging.page, "per_page": paging.per_page, **filters}
        kind = "environments" if path[-1] == "envs" else path[-1]
        sources = [(kind, path)]
        if role_resource is not None:
            sources.append(("resource_roles", (*path[:-1], "resources", role_resource, "roles")))
        items: list[dict[str, Any]] = []

        async def add_page(source: str, route: tuple[str, ...]) -> bool:
            # Keep raw records local so they are released before fetching the next source.
            records = page_items(await self._api.discovery_get(*route, params=params))
            if len(records) > paging.per_page:
                msg = "Permit returned more results than requested."
                raise _invalid(msg)
            resolved: dict[str, UUID] = {}
            for record in records:
                row = scope.check(record, source, route)
                _check_row(row, filters, resolved)
                if source == "resource_roles" and resource_id is not None:
                    _match_id(row.get("resource_id"), resource_id)
                item = project_item(source, row, resource=role_resource)
                if item is not None and (key_contains is None or key_contains in item["key"]):
                    items.append(item)
            return len(records) == paging.per_page

        more = False
        for source, route in sources:
            more |= await add_page(source, route)
        return paging.result(items, more=more)


def _check_filters(kind: CatalogKind, **filters: str | None) -> None:
    allowed: dict[str, set[str]] = {
        "project": {"environments", "tenants", "resources", "roles", "resource_instances"},
        "environment": {"tenants", "resources", "roles", "resource_instances"},
        "tenant": {"resource_instances"},
        "resource": {"roles", "resource_instances"},
        "key_contains": {"resources"},
    }
    for name, value in filters.items():
        if value is not None and kind not in allowed[name]:
            msg = f"{name} does not apply to {kind}. Omit that filter."
            raise _invalid(msg)
