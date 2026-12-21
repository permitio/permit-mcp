"""Every tool against the real Permit API and cloud PDP, and check_permission in a container PDP.

All of it runs in a scratch environment.

Each user talks to their own server, built with `create_server(settings,
identity=bound_user(<their key>))` and reached through the MCP client, as a host would. The
world is described in tests/e2e/scratch.py. A role granted by an approval reaches the cloud
PDP after a policy sync, so those checks poll, bounded by elapsed time.

The last tests send check_permission to a PDP container instead, pinned by digest and run for
the session (tests/e2e/pdp.py), with users of their own, so the cloud PDP's tests decide none
of their answers. They poll the same way. The last test compares the OpenAPI document the
container publishes with the committed PDP inventory, .github/api-specs/pdp.json. Every test
that uses the container has `container_pdp` in its name: CI's e2e-pdp-latest job selects them
with `-k container_pdp`, and tests/test_e2e_pdp.py checks the names.

The texts are legal but hostile: reasons in several scripts, and a 4096-character reviewer
comment (no maximum is documented; the API stores it as text), each compared with what
Permit returns.
"""

from __future__ import annotations

import dataclasses
import os
import subprocess
import sys
from contextlib import asynccontextmanager
from pathlib import Path
from typing import TYPE_CHECKING, Any

import pytest
from mcp.client import Client

from permit_mcp import bound_user, create_server
from tests.e2e.pdp import pdp_image, published_spec
from tests.e2e.scratch import (
    EDITOR,
    OA_APPROVED_ROLE,
    RESOURCE,
    TENANT,
    TENANT_EDITOR,
    VIEWER,
    AdminClient,
    call_tool,
    poll,
)
from tests.support import error_text, payload

if TYPE_CHECKING:
    from collections.abc import AsyncGenerator, Mapping

    from permit_mcp import Settings
    from tests.e2e.pdp import ContainerPdp
    from tests.e2e.scratch import Person, ScratchWorld

# pytest-timeout includes setup. Allow a 10-minute image pull, 5 minutes for container
# readiness and two 2-minute policy syncs, within the 25-minute job.
pytestmark = [pytest.mark.e2e, pytest.mark.timeout(1200)]

ROOT = Path(__file__).resolve().parents[2]
API_COVERAGE = ROOT / ".github" / "scripts" / "api_coverage.py"
PDP_INVENTORY = ROOT / ".github" / "api-specs" / "pdp.json"
ALLOWLIST = ROOT / ".github" / "scripts" / "api_coverage_allowlist.json"
# A PDP, the cloud's or a container, applies a role assignment after a policy sync.
PDP_SYNC_TIMEOUT_SECONDS = 120.0
REASON = 'Need to edit «Q3 report» — für Prüfung ✅ 日本語 עברית "quoted" <b>&amp;</b> \\ end'
LONG_COMMENT = ("Reviewed — ✅ für Prüfung; 日本語のコメント; עברית; «Ωμέγα» <i>&</i> \\ " * 80)[
    :4096
]
REQUESTER_FIELDS = {
    "requesting_user_email": "email",
    "requesting_user_first_name": "first_name",
    "requesting_user_last_name": "last_name",
}


@asynccontextmanager
async def as_user(settings: Settings, person: Person) -> AsyncGenerator[Client, None]:
    """Open an MCP client to a server bound to `person`."""
    server = create_server(settings, identity=bound_user(person.key))
    async with Client(server) as client:
        yield client


async def tool(client: Client, name: str, **arguments: Any) -> Any:  # noqa: ANN401 - JSON
    """Call a tool that must succeed and return its JSON."""
    return payload(await call_tool(client, name, arguments))


async def allowed(client: Client, action: str, instance: str | None = None) -> bool:
    """Return what check_permission answers for the client's user."""
    arguments = {"action": action}
    if instance is not None:
        arguments["resource_instance"] = instance
    answer = await tool(client, "check_permission", **arguments)
    assert set(answer) == {"allowed"}, answer
    result: bool = answer["allowed"]
    return result


def only(listing: Mapping[str, Any], request_id: str) -> dict[str, Any]:
    """Return the one item of a listing with this ID."""
    found = [item for item in listing["data"] if item["id"] == request_id]
    assert len(found) == 1, (request_id, listing)
    item: dict[str, Any] = found[0]
    return item


def assert_listed_as_created(
    item: Mapping[str, Any], created: Mapping[str, Any], requester: Person
) -> None:
    """The listed item holds every field of the created one, and names its requester."""
    assert {key: item.get(key) for key in created} == dict(created)
    for field, source in REQUESTER_FIELDS.items():
        assert item[field] == requester.created[source], field


def assert_decided(
    result: Mapping[str, Any], kind: str, status: str, created: Mapping[str, Any]
) -> dict[str, Any]:
    """The tool reports the decision, and the request is the created one in that status."""
    assert result["status"] == status
    decided: dict[str, Any] = result[kind]
    assert decided["id"] == created["id"]
    assert decided["status"] == status
    assert decided["reason"] == created["reason"]
    return decided


def assert_pending(result: Mapping[str, Any], kind: str) -> dict[str, Any]:
    assert result["status"] == "created"
    created: dict[str, Any] = result[kind]
    assert created["status"] == "pending"
    assert created["reason"] == REASON
    return created


def test_the_world_reads_back_as_created(world: ScratchWorld) -> None:
    api = AdminClient(world.api_url, world.api_key)
    resource = api.request("GET", world.env_path("schema", "resources", RESOURCE))
    sent = world.sent["resource"]
    assert set(resource["actions"]) == set(sent["actions"])
    assert {key: sorted(role["permissions"]) for key, role in resource["roles"].items()} == {
        key: sorted(role["permissions"]) for key, role in sent["roles"].items()
    }
    people = (
        world.requester,
        world.rbac_requester,
        world.reviewer,
        world.pdp_requester,
        world.pdp_rbac_requester,
        world.pdp_bystander,
    )
    for person in people:
        user = api.request("GET", world.env_path("facts", "users", person.key))
        assert user["id"] == person.id
        assert {key: user.get(key) for key in person.created} == dict(person.created)
    for name, body in world.sent.items():
        if not name.startswith("element:"):
            continue
        element = api.request("GET", world.env_path("elements", "config", body["key"]))
        assert element["elements_type"] == body["elements_type"]
        assert body["settings"].items() <= element["settings"].items()
        # The levels that were set; Permit may list other roles under levels of its own.
        read_back = element["roles_to_levels"]
        assert {
            level: sorted(role["id"] for role in read_back.get(level, []))
            for level in body["roles_to_levels"]
        } == {level: sorted(ids) for level, ids in body["roles_to_levels"].items()}


async def test_list_resource_instances_lists_the_scratch_instance(world: ScratchWorld) -> None:
    async with as_user(world.settings(), world.requester) as client:
        listed = await tool(client, "list_resource_instances", per_page=100)
    items = listed["data"] if isinstance(listed, dict) else listed
    found = [item for item in items if item["key"] == world.instance]
    assert len(found) == 1, listed
    assert {key: found[0][key] for key in world.sent["instance"]} == dict(world.sent["instance"])


async def test_rebac_access_requests_are_approved_cancelled_and_denied(
    world: ScratchWorld,
) -> None:
    settings, doc = world.settings(), world.instance
    async with (
        as_user(settings, world.requester) as requester,
        as_user(settings, world.reviewer) as reviewer,
    ):
        assert await allowed(requester, "edit", doc) is False

        create = {"role": EDITOR, "reason": REASON, "resource_instance": doc}
        first = assert_pending(
            await tool(requester, "create_access_request", **create), "access_request"
        )
        listing = {"status": "pending", "resource_instance": doc}
        mine = await tool(requester, "list_access_requests", **listing)
        assert_listed_as_created(only(mine, first["id"]), first, world.requester)
        to_review = await tool(reviewer, "list_access_requests", **listing)
        assert_listed_as_created(only(to_review, first["id"]), first, world.requester)
        fetched = await tool(reviewer, "get_access_request", access_request_id=first["id"])
        assert fetched["access_request"]["id"] == first["id"]
        assert fetched["access_request"]["status"] == "pending"

        approved = assert_decided(
            await tool(
                reviewer,
                "approve_access_request",
                access_request_id=first["id"],
                reviewer_comment=LONG_COMMENT,
            ),
            "access_request",
            "approved",
            first,
        )
        assert approved["reviewer_comment"] == LONG_COMMENT
        assert approved["reviewer_user_id"] == world.reviewer.id
        await poll(
            "the approved requester's edit permission",
            lambda: allowed(requester, "edit", doc),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )

        second = assert_pending(
            await tool(requester, "create_access_request", **create), "access_request"
        )
        assert_decided(
            await tool(
                requester,
                "cancel_access_request",
                access_request_id=second["id"],
                resource_instance=doc,
            ),
            "access_request",
            "canceled",
            second,
        )

        third = assert_pending(
            await tool(requester, "create_access_request", **create), "access_request"
        )
        denied = assert_decided(
            await tool(
                reviewer,
                "deny_access_request",
                access_request_id=third["id"],
                reviewer_comment=LONG_COMMENT,
            ),
            "access_request",
            "denied",
            third,
        )
        assert denied["reviewer_comment"] == LONG_COMMENT

        everything = await tool(reviewer, "list_access_requests", resource_instance=doc)
        statuses = {
            request["id"]: only(everything, request["id"])["status"]
            for request in (first, second, third)
        }
        assert statuses == {
            first["id"]: "approved",
            second["id"]: "canceled",
            third["id"]: "denied",
        }


async def test_rbac_access_request_is_approved_and_grants_the_tenant_role(
    world: ScratchWorld,
) -> None:
    settings = world.rbac_settings()
    async with (
        as_user(settings, world.rbac_requester) as requester,
        as_user(settings, world.reviewer) as reviewer,
    ):
        assert await allowed(requester, "edit") is False

        created = assert_pending(
            await tool(requester, "create_access_request", role=TENANT_EDITOR, reason=REASON),
            "access_request",
        )
        mine = await tool(requester, "list_access_requests", status="pending")
        assert_listed_as_created(only(mine, created["id"]), created, world.rbac_requester)
        to_review = await tool(reviewer, "list_access_requests", status="pending")
        assert_listed_as_created(only(to_review, created["id"]), created, world.rbac_requester)

        assert_decided(
            await tool(
                reviewer,
                "approve_access_request",
                access_request_id=created["id"],
                reviewer_comment=LONG_COMMENT,
            ),
            "access_request",
            "approved",
            created,
        )
        await poll(
            f"the approved requester's edit permission on the {RESOURCE} type in {TENANT}",
            lambda: allowed(requester, "edit"),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )


async def test_a_reviewer_cannot_approve_their_own_access_request(world: ScratchWorld) -> None:
    async with as_user(world.settings(), world.reviewer) as reviewer:
        own = assert_pending(
            await tool(
                reviewer,
                "create_access_request",
                role=VIEWER,
                reason=REASON,
                resource_instance=world.instance,
            ),
            "access_request",
        )
        refused = await call_tool(
            reviewer,
            "approve_access_request",
            {"access_request_id": own["id"], "reviewer_comment": "self-approval"},
        )
        assert "Permit API call to approve access request returned HTTP 403" in error_text(refused)

        still = await tool(
            reviewer, "list_access_requests", status="pending", resource_instance=world.instance
        )
        assert only(still, own["id"])["status"] == "pending"
        assert_decided(
            await tool(
                reviewer,
                "cancel_access_request",
                access_request_id=own["id"],
                resource_instance=world.instance,
            ),
            "access_request",
            "canceled",
            own,
        )


async def test_operation_approvals_are_approved_cancelled_and_denied(
    world: ScratchWorld,
) -> None:
    settings, doc = world.settings(), world.instance
    async with (
        as_user(settings, world.requester) as requester,
        as_user(settings, world.reviewer) as reviewer,
    ):
        assert await allowed(requester, "operate", doc) is False

        create = {"reason": REASON, "resource_instance": doc}
        first = assert_pending(
            await tool(requester, "create_operation_approval", **create), "operation_approval"
        )
        to_review = await tool(
            reviewer, "list_operation_approvals", status="pending", resource_instance=doc
        )
        item = only(to_review, first["id"])
        assert_listed_as_created(item, first, world.requester)
        assert (item["resource_key"], item["resource_instance_key"]) == (RESOURCE, doc)
        fetched = await tool(reviewer, "get_operation_approval", operation_approval_id=first["id"])
        assert fetched["operation_approval"]["id"] == first["id"]
        assert fetched["operation_approval"]["status"] == "pending"

        approved = assert_decided(
            await tool(
                reviewer,
                "approve_operation_approval",
                operation_approval_id=first["id"],
                reviewer_comment=LONG_COMMENT,
            ),
            "operation_approval",
            "approved",
            first,
        )
        assert approved["reviewer_comment"] == LONG_COMMENT
        assert approved["reviewer_user_id"] == world.reviewer.id
        await poll(
            f"the requester's operate permission, which {OA_APPROVED_ROLE} grants",
            lambda: allowed(requester, "operate", doc),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )

        second = assert_pending(
            await tool(requester, "create_operation_approval", **create), "operation_approval"
        )
        assert_decided(
            await tool(requester, "cancel_operation_approval", operation_approval_id=second["id"]),
            "operation_approval",
            "canceled",
            second,
        )

        third = assert_pending(
            await tool(requester, "create_operation_approval", **create), "operation_approval"
        )
        denied = assert_decided(
            await tool(
                reviewer,
                "deny_operation_approval",
                operation_approval_id=third["id"],
                reviewer_comment=LONG_COMMENT,
            ),
            "operation_approval",
            "denied",
            third,
        )
        assert denied["reviewer_comment"] == LONG_COMMENT


def on_container(settings: Settings, pdp: ContainerPdp) -> Settings:
    """The same settings, with permission checks sent to the container PDP."""
    return dataclasses.replace(settings, pdp_url=pdp.url)


async def test_rebac_edit_on_the_instance_is_allowed_by_the_container_pdp_after_approval(
    world: ScratchWorld, container_pdp: ContainerPdp
) -> None:
    settings, doc = on_container(world.settings(), container_pdp), world.instance
    async with (
        as_user(settings, world.pdp_requester) as requester,
        as_user(settings, world.reviewer) as reviewer,
        as_user(settings, world.pdp_bystander) as bystander,
    ):
        # A read allowed first shows the container holds the world's roles, so the denials
        # below are decisions, not missing data.
        await poll(
            "the requester's read permission in the container PDP",
            lambda: allowed(requester, "read", doc),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )
        assert await allowed(requester, "edit", doc) is False

        created = assert_pending(
            await tool(
                requester,
                "create_access_request",
                role=EDITOR,
                reason=REASON,
                resource_instance=doc,
            ),
            "access_request",
        )
        assert_decided(
            await tool(reviewer, "approve_access_request", access_request_id=created["id"]),
            "access_request",
            "approved",
            created,
        )
        await poll(
            "the approved requester's edit permission in the container PDP",
            lambda: allowed(requester, "edit", doc),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )
        assert await allowed(bystander, "read", doc) is True
        assert await allowed(bystander, "edit", doc) is False


async def test_rbac_edit_on_the_type_is_allowed_by_the_container_pdp_after_approval(
    world: ScratchWorld, container_pdp: ContainerPdp
) -> None:
    settings = on_container(world.rbac_settings(), container_pdp)
    async with (
        as_user(settings, world.pdp_rbac_requester) as requester,
        as_user(settings, world.reviewer) as reviewer,
        as_user(settings, world.pdp_bystander) as bystander,
    ):
        await poll(
            f"the requester's read permission on the {RESOURCE} type in the container PDP",
            lambda: allowed(requester, "read"),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )
        assert await allowed(requester, "edit") is False

        created = assert_pending(
            await tool(requester, "create_access_request", role=TENANT_EDITOR, reason=REASON),
            "access_request",
        )
        assert_decided(
            await tool(reviewer, "approve_access_request", access_request_id=created["id"]),
            "access_request",
            "approved",
            created,
        )
        await poll(
            f"the approved requester's edit permission on the {RESOURCE} type in {TENANT}, "
            "in the container PDP",
            lambda: allowed(requester, "edit"),
            expected=True,
            within=PDP_SYNC_TIMEOUT_SECONDS,
        )
        assert await allowed(bystander, "read") is True
        assert await allowed(bystander, "edit") is False


def test_the_container_pdp_publishes_the_committed_pdp_inventory(
    container_pdp: ContainerPdp, tmp_path: Path
) -> None:
    spec = tmp_path / "pdp-openapi.json"
    spec.write_bytes(published_spec(container_pdp.url))
    compared = subprocess.run(  # noqa: S603 - this interpreter, the repository's own script
        [
            sys.executable,
            str(API_COVERAGE),
            "compare",
            "pdp",
            str(spec),
            "--inventory",
            str(PDP_INVENTORY),
            "--allowlist",
            str(ALLOWLIST),
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    assert compared.returncode == 0, (
        f"{pdp_image(os.environ)} publishes a POST /allowed other than the committed "
        f"inventory's:\n{compared.stdout}{compared.stderr}"
    )
