"""Discovery returns only the identifiers and schema fields needed by MCP clients."""

import pytest

from permit_mcp._log import redact_during_call
from permit_mcp.discovery_data import page_items, project_item
from permit_mcp.permit_api import PermitApiError

_NAMED = {"id": "abc", "key": "document", "name": "Document"}
_PRIVATE = {"attributes": {"internal": "hidden"}, "description": "hidden"}


@pytest.mark.parametrize("items", [[], [_NAMED]])
def test_read_list_or_paginated_data(items: list[object]) -> None:
    assert page_items(items) == items
    assert page_items({"data": items, "page_count": 1, "total_count": len(items)}) == items


@pytest.mark.parametrize("response", [None, {}, {"data": {}}, ["hidden"], {"data": [None]}])
def test_refuse_malformed_pages(response: object) -> None:
    with pytest.raises(PermitApiError, match="page") as caught:
        page_items(response)
    assert "hidden" not in str(caught.value)


@pytest.mark.parametrize("kind", ["projects", "environments", "tenants"])
def test_named_entries_exclude_private_settings(kind: str) -> None:
    record = _NAMED | _PRIVATE | {"email_config": {"password": "hidden"}}
    assert project_item(kind, record) == _NAMED


def test_user_excludes_profile_and_memberships() -> None:
    record = _NAMED | _PRIVATE | {"email": "hidden", "associated_tenants": ["hidden"]}
    assert project_item("users", record) == {"id": "abc", "key": "document"}


def test_instance_excludes_attributes_and_relationships() -> None:
    instance = {"id": "i", "key": "budget", "tenant": "team", "resource": "document"}
    record = instance | _PRIVATE | {"relationships": ["hidden"]}
    assert project_item("resource_instances", record) == instance


@pytest.mark.parametrize("instance", [None, "document:budget"])
def test_assignment_returns_only_binding(instance: str | None) -> None:
    assignment = {"id": "a", "role": "editor", "user": "alex", "tenant": "team"}
    record = assignment | _PRIVATE | {"resource_instance": instance}
    assert project_item("role_assignments", record) == assignment | {"resource_instance": instance}


def test_assignment_allows_missing_optional_fields() -> None:
    assignment = {"id": "a", "role": "editor", "user": "alex"}
    assert project_item("role_assignments", assignment) == assignment | {
        "tenant": None,
        "resource_instance": None,
    }


def test_resource_sorts_action_and_role_keys_without_nested_data() -> None:
    record = (
        _NAMED
        | _PRIVATE
        | {
            "actions": {"write": _PRIVATE, "read": {}},
            "roles": {"viewer": {"permissions": ["read"]}, "author": {}},
        }
    )
    assert project_item("resources", record) == _NAMED | {
        "actions": ["read", "write"],
        "roles": ["author", "viewer"],
    }


def test_role_filter_matches_a_complete_resource_key_and_keeps_qualified_permissions() -> None:
    permissions = ["document:write", "documents:read", "document:group"]
    record = _NAMED | _PRIVATE | {"permissions": permissions}
    assert project_item("roles", record) == _NAMED | {
        "scope": "top-level",
        "permissions": permissions,
    }
    assert project_item("roles", record, resource="document") == _NAMED | {
        "scope": "top-level",
        "permissions": ["document:write", "document:group"],
    }
    assert project_item("roles", record, resource="doc") is None


def test_resource_role_permission_keys_are_unqualified() -> None:
    record = _NAMED | _PRIVATE | {"resource": "document", "permissions": ["read", "group"]}
    assert project_item("resource_roles", record, resource="document") == _NAMED | {
        "scope": "document",
        "permissions": ["read", "group"],
    }


def test_empty_collections() -> None:
    assert project_item("roles", _NAMED | {"permissions": None}) == _NAMED | {
        "scope": "top-level",
        "permissions": [],
    }
    assert project_item("resources", _NAMED) == _NAMED | {"actions": [], "roles": []}


@pytest.mark.parametrize(
    ("kind", "record"),
    [
        ("unknown", _NAMED),
        ("projects", "hidden"),
        ("environments", {"key": "dev", "name": "hidden"}),
        ("tenants", _NAMED | {"name": ["hidden"]}),
        ("users", _NAMED | {"key": "  "}),
        ("roles", _NAMED | {"permissions": "hidden"}),
        ("roles", _NAMED | {"permissions": [{"raw": "hidden"}]}),
        ("resources", _NAMED | {"actions": ["hidden"]}),
        ("resources", _NAMED | {"actions": {"read": "hidden"}}),
        ("tenants", _NAMED | {"name": "\ud800"}),
        ("resources", _NAMED | {"roles": {"": {}}}),
        ("resource_roles", _NAMED),
        ("role_assignments", {"id": "a", "user": "alex", "role": {"name": "hidden"}}),
        ("role_assignments", {"id": "a", "user": "alex", "role": "editor", "tenant": {}}),
        ("resource_instances", _NAMED | {"tenant": "team", "resource": ["hidden"]}),
    ],
)
def test_malformed_items_never_echo_the_payload(kind: str, record: object) -> None:
    with pytest.raises(PermitApiError, match="discovery") as caught:
        project_item(kind, record)
    assert "hidden" not in str(caught.value)


@pytest.mark.parametrize(
    ("kind", "fields"),
    [
        ("users", {"key": "prefix-hidden-value"}),
        ("tenants", {"name": "%68idden-value"}),
        ("roles", {"permissions": ["document:hidden-value"]}),
        ("resources", {"actions": {"hidden-value": {}}}),
        ("resources", {"roles": {"hidden-value": {}}}),
    ],
)
def test_never_return_credentials_in_projected_values(kind: str, fields: dict[str, object]) -> None:
    with redact_during_call("hidden-value"), pytest.raises(PermitApiError) as caught:
        project_item(kind, _NAMED | fields)
    assert "hidden-value" not in str(caught.value)
