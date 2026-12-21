"""Allowlisted views of Permit API responses for read-only discovery."""

import re
from typing import Any, Never

from permit_mcp._log import scrub
from permit_mcp.permit_api import PermitApiError


def _invalid(detail: str) -> Never:
    operation = "read discovery data"
    raise PermitApiError(operation, None, detail)


def page_items(response: object) -> list[object]:
    """Read one page of unprojected records, with or without the pagination envelope.

    Args:
        response: A JSON list or a Permit paginated result.

    Returns:
        The page's records for validation and projection by `project_item`.

    Raises:
        PermitApiError: The page does not contain a list of objects.
    """
    items = response.get("data") if isinstance(response, dict) else response
    if not isinstance(items, list) or not all(isinstance(item, dict) for item in items):
        _invalid("expected a page of JSON objects")
    return items


def _text(value: object, field: str) -> str:
    if not isinstance(value, str) or (field != "name" and not value.strip()):
        _invalid(f"missing or invalid {field} in response")
    if re.search(r"[\ud800-\udfff]", value):
        _invalid(f"invalid Unicode in {field}")
    # Redaction would silently change a key that the client might use in a later call.
    if scrub(value) != value:
        _invalid("the response contains a registered credential")
    return value


def _keys(value: object, field: str) -> list[str]:
    if not isinstance(value, dict) or not all(isinstance(entry, dict) for entry in value.values()):
        _invalid(f"expected a mapping of {field} to objects in response")
    return sorted(_text(key, field) for key in value)


def _permissions(value: object, resource: str | None) -> list[str] | None:
    if value is None:
        value = []
    if not isinstance(value, list):
        _invalid("expected a list of permissions in response")
    permissions = [_text(permission, "permission") for permission in value]
    if resource is None:
        return permissions
    prefix = f"{resource}:"
    return [permission for permission in permissions if permission.startswith(prefix)] or None


def _resource_scope(value: object, expected: str | None) -> str:
    key = _text(value, "resource")
    if key != expected:
        _invalid("resource role belongs to a different resource")
    return key


def project_item(
    kind: str, record: object, *, resource: str | None = None
) -> dict[str, Any] | None:
    """Project one record onto the fields exposed by discovery.

    Args:
        kind: The plural name of the API collection.
        record: One JSON object from the API.
        resource: Required scope for resource roles. For tenant roles, retain only
            direct permissions on this resource key when supplied.

    Returns:
        A compact record, or None for a tenant role with no matching permission.

    Raises:
        PermitApiError: An unsupported collection, invalid record or credential in the output.
    """
    if not isinstance(record, dict):
        _invalid("expected a JSON object")
    item: dict[str, Any] = {"id": _text(record.get("id"), "id")}
    if kind == "role_assignments":
        item["user"] = _text(record.get("user"), "user")
        item["role"] = _text(record.get("role"), "role")
        for field in ("tenant", "resource_instance"):
            value = record.get(field)
            item[field] = None if value is None else _text(value, field)
        return item

    item["key"] = _text(record.get("key"), "key")
    if kind == "users":
        return item
    if kind == "resource_instances":
        item["tenant"] = _text(record.get("tenant"), "tenant")
        item["resource"] = _text(record.get("resource"), "resource")
        return item

    item["name"] = _text(record.get("name"), "name")
    if kind == "resources":
        item["actions"] = _keys(record.get("actions", {}), "actions")
        item["roles"] = _keys(record.get("roles", {}), "roles")
    elif kind in {"roles", "resource_roles"}:
        permissions = _permissions(record.get("permissions"), resource if kind == "roles" else None)
        if permissions is None:
            return None
        item["scope"] = (
            "top-level" if kind == "roles" else _resource_scope(record.get("resource"), resource)
        )
        item["permissions"] = permissions
    elif kind not in {"projects", "environments", "tenants"}:
        _invalid("unsupported discovery collection")
    return item
