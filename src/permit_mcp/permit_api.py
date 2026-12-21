"""The Permit API and PDP calls the tools make. The only module that sends HTTP requests.

The access-request and operation-approval calls both act with the permissions of the acting
user. Before a decision or cancellation, the server checks the pending request with that
user's Elements login. The facts endpoints name the user in the path. Permit applies the
user's Elements permissions and enforces ownership and the prohibition on self-approval.
Listing resource instances uses the server's API key. The permission check asks the PDP about
the acting user, and authenticates to the PDP with the server's API key.
"""

import asyncio
import http.client
import json
import os
import ssl
import urllib.parse
import urllib.request
import weakref
from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from typing import Any, Literal, TypeVar
from uuid import UUID

import aiohttp
import certifi

from permit_mcp._log import redact_during_call, redact_recent, scrub
from permit_mcp.config import (
    BEARER_TOKEN,
    DEFAULT_PDP_URL,
    ENV_VARS,
    ConfigError,
    Settings,
    is_loopback,
)

MAX_ERROR_BODY = 2000
MAX_RESPONSE_BYTES = 4 * 1024 * 1024
MAX_IN_FLIGHT = 16
REQUEST_TIMEOUT_SECONDS = 30

Decision = Literal["approve", "deny"]
ElementSetting = Literal["access_request_element", "operation_approval_element"]
_T = TypeVar("_T")

_API = "Permit API"
_PDP = "PDP"
_SCOPE_OPERATION = "resolve the API key's environment"
_READ_SCOPE = "verify the configured request scope"
_UNAVAILABLE = "the request is unavailable in the configured scope"
_UNCONFIRMED = "could not verify the change. Please check the request status before retrying."
_CANCEL_PAGE_SIZE = 100
_CANCEL_MAX_PAGES = 5

_PDP_NOT_FOUND_HINT = (
    f"The URL in {ENV_VARS['pdp_url']} does not answer permission checks. Set it to a "
    f"Permit PDP: the cloud PDP ({DEFAULT_PDP_URL}) or a container PDP. "
    "The Permit API is not a PDP."
)


def _verified_context() -> ssl.SSLContext:
    """Load only the selected CA store for this server's connector (PER-17672)."""
    try:
        if cafile := os.environ.get("SSL_CERT_FILE"):
            context = ssl.create_default_context(cafile=cafile)
        elif capath := os.environ.get("SSL_CERT_DIR"):
            context = ssl.create_default_context(capath=capath)
        else:
            context = ssl.create_default_context(cafile=certifi.where())
    except OSError:
        msg = "Cannot load trusted certificates. Check SSL_CERT_FILE and SSL_CERT_DIR."
        raise ConfigError(msg) from None
    context.set_alpn_protocols(("http/1.1",))
    return context


class PermitApiError(Exception):
    """A Permit API or PDP call failed, or was refused before it was sent.

    Attributes:
        operation: What the call was for, such as "approve access request".
        status: The HTTP status of the response, or None when there was no usable HTTP
            answer (the API was unreachable or timed out, the answer was a failed Elements
            login, or the call was refused before it was sent).
        body: A local explanation, with registered secrets redacted, cut to 2000 characters.
        service: Who was called: "Permit API" or "PDP".

    """

    def __init__(
        self, operation: str, status: int | None, body: str, *, service: str = _API
    ) -> None:
        """Build the error; `body` is redacted, then truncated, here.

        Args:
            operation: What the call was for.
            status: The HTTP status, or None.
            body: A local explanation of the failure.
            service: Who was called, named at the start of the message.

        """
        self.operation = operation
        self.status = status
        self.service = service
        # Redacted before it is cut, so a secret that straddles the cut cannot leak in part.
        self.body = scrub(body)[:MAX_ERROR_BODY]
        if status is None:
            message = f"{service} call to {operation} failed: {self.body}"
        else:
            message = f"{service} call to {operation} returned HTTP {status}: {self.body}"
        super().__init__(message)


@dataclass(frozen=True)
class _Environment:
    organization: str
    project: str
    environment: str

    def contains(self, record: Mapping[str, object]) -> bool:
        """Check the environment hierarchy returned by the API key scope endpoint."""
        return (
            _identifier_matches(record.get("organization_id"), self.organization)
            and _identifier_matches(record.get("project_id"), self.project)
            and _identifier_matches(record.get("environment_id"), self.environment)
        )


@dataclass(frozen=True, kw_only=True)
class _ReadScope:
    """Canonical identifiers for one element. Only configuration is shared across users."""

    scope: _Environment
    tenant: UUID
    element: UUID
    resource: UUID
    kind: str

    def includes(self, record: object) -> bool:
        """Check the stored IDs, including the issuing element, before exposing a record."""
        if not isinstance(record, dict):
            return False
        details = record.get("access_request_details")
        return (
            isinstance(details, dict)
            and _uuid(record.get("id")) is not None
            and record.get("type") == self.kind
            and record.get("status") in ("pending", "approved", "denied", "canceled")
            and self.scope.contains(record)
            and _uuid(details.get("tenant")) == self.tenant
            and _uuid(details.get("element_config_id")) == self.element
            and _uuid(details.get("resource")) == self.resource
        )


def _uuid(value: object) -> UUID | None:
    """Permit stores UUIDs inside request details as hex and returns dashed IDs elsewhere."""
    if not isinstance(value, str):
        return None
    try:
        return UUID(value)
    except ValueError:
        return None


def _identifier_matches(actual: object, expected: str) -> bool:
    if actual == expected:
        return True
    parsed = _uuid(actual)
    return parsed is not None and parsed == _uuid(expected)


class PermitApi:
    """Calls the Permit API for one server, through one HTTP session.

    One instance belongs to one event loop: the first call opens the session on the running
    loop, and every later call must run on that loop. `aclose()` closes the session, and a
    call made after it opens a new one. When an instance with an open session is garbage
    collected, or still exists at interpreter exit, and `aclose()` was not called, a
    finalizer closes the session's connections without the event loop
    (`_close_unawaited`). Like the loop it belongs to, an instance is not carried across
    `fork()`. Cookies are never stored, so nothing one call receives is sent by another.
    Redirects are not followed. Loopback HTTP requests bypass proxies. Other requests use
    HTTP_PROXY, HTTPS_PROXY and NO_PROXY or the system settings. A netrc file is never read.
    The project and environment of the API key are asked for once and kept.
    """

    def __init__(self, settings: Settings) -> None:
        """Prepare the calls; no request is sent until the first call.

        Args:
            settings: The validated server settings.

        """
        self._settings = settings
        self._ssl = _verified_context()
        self._slots = asyncio.Semaphore(MAX_IN_FLIGHT)
        self._session: aiohttp.ClientSession | None = None
        self._finalizer: weakref.finalize[[aiohttp.ClientSession], PermitApi] | None = None
        self._scope_lock = asyncio.Lock()
        self._scope: _Environment | None = None
        self._read_scopes: dict[ElementSetting, _ReadScope] = {}
        self._read_scope_lock = asyncio.Lock()

    async def aclose(self) -> None:
        """Close the HTTP session. Calling it again, or before any call, does nothing.

        A later call opens a new session. After it, garbage collection of this instance
        closes nothing.
        """
        session, self._session = self._session, None
        self._read_scopes.clear()
        self._detach_finalizer()
        if session is not None and not session.closed:
            await session.close()

    async def discovery_get(
        self, *segments: str, params: Mapping[str, str | int] | None = None
    ) -> object:
        """Read a discovery endpoint using the shared bounded transport.

        Args:
            *segments: Individual v2 path components chosen by the discovery handlers.
            params: Filters and pagination, encoded separately from the path.

        Returns:
            Untrusted JSON for the handler to validate and project.
        """
        return await self._call(
            "read the Permit catalog",
            "GET",
            self._url("v2", *segments),
            token=self._settings.discovery_api_key,
            params=params,
        )

    async def list_resource_instances(self, *, page: int, per_page: int) -> object:
        """List the instances of the configured resource type in the configured tenant.

        The listing uses the server's API key: it is not filtered by any user's permissions.

        Args:
            page: Page number, from 1.
            per_page: Results per page.

        Returns:
            The API's JSON as returned.

        """
        return await self._call(
            "list resource instances",
            "GET",
            await self._environment_url("facts", "resource_instances"),
            params={
                "tenant": self._settings.tenant,
                "resource": self._settings.resource,
                "page": page,
                "per_page": per_page,
            },
        )

    async def create_access_request(
        self, user: str, *, role: str, reason: str, resource_instance: str | None
    ) -> object:
        """File an access request for `user` for `role` on the configured resource.

        Args:
            user: Key of the acting user, who requests the access.
            role: Key of the requested role.
            reason: Why the access is needed.
            resource_instance: Key or ID of one resource instance, or None for the type.

        Returns:
            The verified pending access request.

        """
        details = {
            "tenant": self._settings.tenant,
            "resource": self._settings.resource,
            "role": role,
        }
        if resource_instance is not None:
            details["resource_instance"] = resource_instance
        return await self._create_request(
            await self._access_requests_url(user),
            setting="access_request_element",
            details=details,
            reason=reason,
        )

    async def list_access_requests(  # noqa: PLR0913 - keyword-only, one per API filter
        self,
        user: str,
        *,
        status: str | None,
        role: str | None,
        resource_instance: str | None,
        page: int,
        per_page: int,
    ) -> object:
        """List the access requests of the configured element that `user` may see.

        The element scopes the listing, so no resource filter is sent. Permit compares that
        filter with what it stores for each request, and for an RBAC element the two never
        match, so the listing would be empty.

        Args:
            user: Key of the acting user.
            status: Only requests with this status, or None for all.
            role: Only requests for this role key, or None for all.
            resource_instance: Only requests on this resource instance, or None for all.
            page: Page number, from 1.
            per_page: Results per page.

        Returns:
            A page containing only the verified requests in `data`.

        """
        query: dict[str, str | int | None] = {
            "status": status,
            "role": role,
            "resource_instance_id": resource_instance,
            "page": page,
            "per_page": per_page,
        }
        result = await self._call(
            "list access requests",
            "GET",
            await self._access_requests_url(user),
            params=_without_none(query),
        )
        return await self._checked_page(result, "access_request_element")

    async def decide_access_request(
        self,
        user: str,
        access_request_id: UUID,
        *,
        decision: Decision,
        reviewer_comment: str | None,
    ) -> object:
        """Approve or deny an access request as `user`; approving grants the requested role.

        Args:
            user: Key of the acting user, who reviews the request.
            access_request_id: ID of the access request.
            decision: "approve" or "deny".
            reviewer_comment: A comment stored with the decision, or None.

        Returns:
            The verified acknowledgement, or None for HTTP 204.

        """
        return await self._change_request(
            user,
            access_request_id,
            setting="access_request_element",
            action=decision,
            reviewer_comment=reviewer_comment,
        )

    async def cancel_access_request(
        self, user: str, access_request_id: UUID, *, resource_instance: str | None = None
    ) -> object:
        """Cancel an access request as `user`, with an Elements login of that user.

        Withdraws a pending request the acting user filed; Permit refuses otherwise.

        Args:
            user: Key of the acting user, who filed the request.
            access_request_id: ID of the access request.
            resource_instance: Instance key or ID for a ReBAC requester's pending list.

        Returns:
            The verified acknowledgement, or None for HTTP 204.

        """
        return await self._change_request(
            user,
            access_request_id,
            setting="access_request_element",
            action="cancel",
            resource_instance=resource_instance,
        )

    async def create_operation_approval(
        self, user: str, *, reason: str, resource_instance: str | None
    ) -> object:
        """File an operation approval request as `user` on the configured resource.

        Args:
            user: Key of the acting user, who requests the approval.
            reason: Why the operation is needed.
            resource_instance: Key or ID of one resource instance, or None for the type.

        Returns:
            The verified pending operation approval.

        """
        details = {"tenant": self._settings.tenant, "resource": self._settings.resource}
        if resource_instance is not None:
            details["resource_instance"] = resource_instance
        setting: ElementSetting = "operation_approval_element"
        url = await self._elements_config_url(setting, "operation_approval")
        token = await self._elements_token(user)
        with redact_during_call(token):
            return await self._create_request(
                url, setting=setting, details=details, reason=reason, token=token
            )

    async def _create_request(
        self,
        url: str,
        *,
        setting: ElementSetting,
        details: Mapping[str, str],
        reason: str,
        token: str | None = None,
    ) -> object:
        """Resolve the configured IDs before writing and verify the pending record."""
        scope = await self._read_scope(setting)
        operation = f"create {scope.kind.replace('_', ' ')}"
        try:
            result = await self._call(
                operation,
                "POST",
                url,
                json_body={"access_request_details": details, "reason": reason},
                token=token,
            )
        except PermitApiError as exc:
            if (
                exc.status is not None
                and http.HTTPStatus.MULTIPLE_CHOICES
                <= exc.status
                < http.HTTPStatus.INTERNAL_SERVER_ERROR
            ):
                raise
            raise PermitApiError(operation, exc.status, _UNCONFIRMED) from None
        if (
            not isinstance(result, dict)
            or result.get("status") != "pending"
            or not scope.includes(result)
        ):
            raise PermitApiError(operation, None, _UNCONFIRMED)
        return result

    async def list_operation_approvals(
        self,
        user: str,
        *,
        status: str | None,
        resource_instance: str | None,
        page: int,
        per_page: int,
    ) -> object:
        """List the operation approvals of the configured element that `user` may see.

        Permit's operation-approval listing is not scoped by the element in its path, so the
        server's resource scopes it.

        Args:
            user: Key of the acting user.
            status: Only approvals with this status, or None for all.
            resource_instance: Only approvals on this resource instance, or None for all.
            page: Page number, from 1.
            per_page: Results per page.

        Returns:
            A page containing only the verified approvals in `data`.

        """
        query: dict[str, str | int | None] = {
            "resource": self._settings.resource,
            "status": status,
            "resource_instance": resource_instance,
            "page": page,
            "per_page": per_page,
        }
        result = await self._elements_call(
            user,
            "list operation approvals",
            "GET",
            await self._elements_config_url("operation_approval_element", "operation_approval"),
            params=_without_none(query),
        )
        return await self._checked_page(result, "operation_approval_element")

    async def get_request(
        self, user: str, request_id: UUID, *, setting: ElementSetting
    ) -> dict[str, Any]:
        """Read one access request or operation approval through the caller's Elements login.

        Args:
            user: Key of the acting user.
            request_id: ID of the request to retrieve.
            setting: The configured element for this family of requests.

        Returns:
            The API's record after its ID and scope have been checked.

        Raises:
            PermitApiError: The caller cannot read this request or its scope cannot be verified.
        """
        if setting == "access_request_element":
            operation, collection = "get access request", "access_requests"
        else:
            operation, collection = "get operation approval", "operation_approval"
        url = await self._elements_config_url(setting, collection, str(request_id))
        record = await self._elements_call(user, operation, "GET", url)
        if not isinstance(record, dict) or _uuid(record.get("id")) != request_id:
            raise PermitApiError(operation, None, _UNAVAILABLE)
        scope = await self._read_scope(setting)
        if not scope.includes(record):
            raise PermitApiError(operation, None, _UNAVAILABLE)
        return record

    async def _checked_page(self, page: object, setting: ElementSetting) -> object:
        data = page.get("data") if isinstance(page, dict) else None
        if not isinstance(data, list):
            return None  # The tool reports a malformed page without exposing the response.
        if data:
            scope = await self._read_scope(setting)
            if not all(scope.includes(item) for item in data):
                operation = f"list {scope.kind.replace('_', ' ')}s"
                raise PermitApiError(operation, None, _UNAVAILABLE)
        # Even on an empty page, totals can include other tenants' access requests,
        # other elements' approvals and approvals the caller cannot review.
        return {"data": data}

    async def _read_scope(self, setting: ElementSetting) -> _ReadScope:
        """Resolve only the server's configured keys once per element and session."""
        if setting in self._read_scopes:
            return self._read_scopes[setting]
        try:
            async with asyncio.timeout(REQUEST_TIMEOUT_SECONDS), self._read_scope_lock:
                if setting not in self._read_scopes:
                    self._read_scopes[setting] = await self._fetch_read_scope(setting)
                return self._read_scopes[setting]
        except TimeoutError:
            raise PermitApiError(_READ_SCOPE, None, "the lookup timed out") from None
        except PermitApiError as exc:
            # These lookups run with the server's key. Never relay privileged response bodies.
            raise PermitApiError(_READ_SCOPE, exc.status, "cannot resolve metadata") from None

    async def _fetch_read_scope(self, setting: ElementSetting) -> _ReadScope:
        element = _element(getattr(self._settings, setting), setting)
        config, element_id = await self._metadata("elements", "config", element)
        access = setting == "access_request_element"
        expected = "user_management" if access else "approval_management"
        settings = config.get("settings")
        # Permit sets is_active when the embedded UI loads. A new element starts inactive.
        if config.get("elements_type") != expected or not isinstance(settings, dict):
            raise PermitApiError(_READ_SCOPE, None, "unexpected element configuration")
        # The API stores tenant-wide roles against the built-in tenant resource.
        resource = self._settings.resource
        if access and str(settings.get("configureType", "")).lower() != "rebac":
            resource = "__tenant"
        _, tenant_id = await self._metadata("facts", "tenants", self._settings.tenant)
        _, resource_id = await self._metadata("schema", "resources", resource)
        return _ReadScope(
            scope=await self._key_scope(),
            tenant=tenant_id,
            element=element_id,
            resource=resource_id,
            kind="access_request" if access else "operation_approval",
        )

    async def _metadata(self, api: str, collection: str, key: str) -> tuple[dict[str, Any], UUID]:
        """Require an exact key match. Only elements may also be configured by ID."""
        url = await self._environment_url(api, collection, key)
        response = await self._call(_READ_SCOPE, "GET", url)
        scope = await self._key_scope()
        if isinstance(response, dict):
            identifier = _uuid(response.get("id"))
            if (
                identifier is not None
                and (response.get("key") == key or (api == "elements" and identifier == _uuid(key)))
                and scope.contains(response)
            ):
                return response, identifier
        raise PermitApiError(_READ_SCOPE, None, "unexpected metadata")

    async def decide_operation_approval(
        self,
        user: str,
        operation_approval_id: UUID,
        *,
        decision: Decision,
        reviewer_comment: str | None,
    ) -> object:
        """Approve or deny an operation approval request as `user`.

        Args:
            user: Key of the acting user, who reviews the request.
            operation_approval_id: ID of the operation approval.
            decision: "approve" or "deny".
            reviewer_comment: A comment stored with the decision, or None.

        Returns:
            The verified acknowledgement, or None for HTTP 204.

        """
        return await self._change_request(
            user,
            operation_approval_id,
            setting="operation_approval_element",
            action=decision,
            reviewer_comment=reviewer_comment,
        )

    async def cancel_operation_approval(self, user: str, operation_approval_id: UUID) -> object:
        """Cancel an operation approval request as `user`.

        Withdraws a pending request the acting user filed; Permit refuses otherwise.

        Args:
            user: Key of the acting user, who filed the request.
            operation_approval_id: ID of the operation approval.

        Returns:
            The verified acknowledgement, or None for HTTP 204.

        """
        return await self._change_request(
            user,
            operation_approval_id,
            setting="operation_approval_element",
            action="cancel",
        )

    async def _change_request(  # noqa: PLR0913 - keyword-only request options
        self,
        user: str,
        request_id: UUID,
        *,
        setting: ElementSetting,
        action: Decision | Literal["cancel"],
        reviewer_comment: str | None = None,
        resource_instance: str | None = None,
    ) -> object:
        """Check the stored request before writing. The PUT path alone does not scope its ID."""
        access = setting == "access_request_element"
        facts = access and action != "cancel"
        if facts:
            url = await self._access_requests_url(user, str(request_id), action)
        else:
            collection = "access_requests" if access else "operation_approval"
            url = await self._elements_config_url(setting, collection, str(request_id), action)

        try:
            record = await self.get_request(user, request_id, setting=setting)
        except PermitApiError as exc:
            # A requester without review permissions may see their own request only in a list.
            if (
                action != "cancel"
                or not access
                or exc.operation != "get access request"
                or exc.status != http.HTTPStatus.FORBIDDEN
            ):
                raise
            record = await self._listed_access_request(user, request_id, resource_instance)

        scope = await self._read_scope(setting)
        operation = f"{action} {scope.kind.replace('_', ' ')}"
        if record.get("status") != "pending":
            raise PermitApiError(operation, None, "the request is no longer pending")
        body = None if action == "cancel" else _without_none({"reviewer_comment": reviewer_comment})
        if facts:
            result = await self._call(operation, "PUT", url, json_body=body)
        else:
            result = await self._elements_call(user, operation, "PUT", url, json_body=body)

        expected = {"approve": "approved", "deny": "denied", "cancel": "canceled"}[action]
        if result is None:  # Only HTTP 204 may omit the acknowledgement.
            return None
        if (
            not isinstance(result, dict)
            or _uuid(result.get("id")) != request_id
            or result.get("status") != expected
            or (result.keys() != {"id", "status"} and not scope.includes(result))
        ):
            raise PermitApiError(operation, None, _UNCONFIRMED)
        return result

    async def _listed_access_request(
        self, user: str, request_id: UUID, resource_instance: str | None
    ) -> dict[str, Any]:
        """Find one matching record on the caller's scope-checked pages, ignoring totals."""
        for page in range(1, _CANCEL_MAX_PAGES + 1):
            listing = await self.list_access_requests(
                user,
                status="pending",
                role=None,
                resource_instance=resource_instance,
                page=page,
                per_page=_CANCEL_PAGE_SIZE,
            )
            items = listing.get("data") if isinstance(listing, dict) else None
            if not isinstance(items, list) or len(items) > _CANCEL_PAGE_SIZE:
                break
            matches = [
                item
                for item in items
                if isinstance(item, dict) and _uuid(item.get("id")) == request_id
            ]
            if len(matches) == 1:
                return matches[0]
            if matches or len(items) < _CANCEL_PAGE_SIZE:
                break
        operation = "cancel access request"
        raise PermitApiError(operation, None, _UNAVAILABLE)

    async def check_permission(
        self, user: str, *, action: str, resource_instance: str | None
    ) -> bool:
        """Ask the PDP whether `user` may perform `action` on the configured resource.

        The check is in the configured tenant, on the resource type or on one instance of
        it, with an empty context. It is sent to `pdp_url` with the server's API key.

        Args:
            user: Key of the acting user.
            action: Key of the action, such as "read".
            resource_instance: Key of one resource instance, or None for the type.

        Returns:
            The PDP's decision.

        Raises:
            PermitApiError: The PDP failed, or answered without a boolean "allow". The error
                of a 404 answer starts with which PDP to set.

        """
        if self._settings.mode == "mixed":
            # Verify the primary key before forwarding it to a separately configured PDP.
            await self._key_scope()
        operation = "check permission"
        resource = {"type": self._settings.resource, "tenant": self._settings.tenant}
        if resource_instance is not None:
            resource["key"] = resource_instance
        body = {"user": {"key": user}, "action": action, "resource": resource, "context": {}}
        url = f"{self._settings.pdp_url}/allowed"
        try:
            decision = await self._call(operation, "POST", url, json_body=body, service=_PDP)
        except PermitApiError as exc:
            if exc.status != http.HTTPStatus.NOT_FOUND:
                raise
            raise PermitApiError(operation, exc.status, _PDP_NOT_FOUND_HINT, service=_PDP) from exc
        allow = decision.get("allow") if isinstance(decision, dict) else None
        if not isinstance(allow, bool):
            raise PermitApiError(
                operation, None, "the PDP answered without a boolean allow", service=_PDP
            )
        return allow

    async def _key_scope(self) -> _Environment:
        """Return the API key's environment hierarchy, asked for once."""
        if self._scope is not None:
            return self._scope
        try:
            # A failed lookup must not make each waiter pay another full request timeout.
            async with asyncio.timeout(REQUEST_TIMEOUT_SECONDS), self._scope_lock:
                if self._scope is None:
                    self._scope = await self._fetch_key_scope()
                return self._scope
        except TimeoutError as exc:
            raise PermitApiError(
                _SCOPE_OPERATION,
                None,
                f"the lookup timed out after {REQUEST_TIMEOUT_SECONDS} seconds",
            ) from exc

    async def _fetch_key_scope(self) -> _Environment:
        operation = _SCOPE_OPERATION
        scope = await self._call(operation, "GET", self._url("v2", "api-key", "scope"))
        if not isinstance(scope, dict):
            raise PermitApiError(operation, None, "the response is not a JSON object")
        organization = scope.get("organization_id")
        if not isinstance(organization, str) or not organization.strip():
            raise PermitApiError(operation, None, "the response has no organization ID")
        project, environment = scope.get("project_id"), scope.get("environment_id")
        if not (isinstance(project, str) and project.strip()):
            level = "an organization"
        elif not (isinstance(environment, str) and environment.strip()):
            level = "a project"
        else:
            _check_segments((project, environment))
            return _Environment(organization, project, environment)
        raise PermitApiError(
            operation,
            None,
            f"{ENV_VARS['api_key']} is {level}-level API key; this server needs an "
            "environment-level API key.",
        )

    async def _verify_user_key(self, user: str) -> None:
        """Reject UUID keys that Permit could resolve as another user's internal ID."""
        candidate = _uuid(user)
        if candidate is None:
            return
        operation = "verify the acting user's key"
        unavailable = "The caller's Permit user key could not be verified unambiguously."
        # The facts and Elements endpoints interpret a UUID as an ID *or* an exact key.
        # A second spelling changes the key match but preserves the ID match.
        other = candidate.hex if user != candidate.hex else str(candidate)
        if user.strip("{}") != user:
            raise PermitApiError(operation, None, unavailable)
        record = await self._lookup_user_key(user)
        scope = await self._key_scope()
        if (
            not isinstance(record, dict)
            or record.get("key") != user
            or _uuid(record.get("id")) is None
            or not scope.contains(record)
        ):
            raise PermitApiError(operation, None, unavailable)
        if _uuid(record["id"]) != candidate:
            await self._lookup_user_key(other, require_missing=True)

    async def _lookup_user_key(self, user: str, *, require_missing: bool = False) -> object:
        """Use only an explicit 404 as evidence that the alternate ID does not exist."""
        operation = "verify the acting user's key"
        unavailable = "The caller's Permit user key could not be verified unambiguously."
        try:
            lookup = await self._environment_url("facts", "users", user)
            record = await self._call(operation, "GET", lookup)
        except PermitApiError as exc:
            if require_missing and exc.status == http.HTTPStatus.NOT_FOUND:
                return None
            raise PermitApiError(operation, exc.status, unavailable) from None
        if require_missing:
            raise PermitApiError(operation, None, unavailable)
        return record

    async def _access_requests_url(self, user: str, *extra: str) -> str:
        await self._verify_user_key(user)
        element = _element(self._settings.access_request_element, "access_request_element")
        return await self._environment_url(
            "facts", "access_requests", element, "user", user,
            "tenant", self._settings.tenant, *extra,
        )  # fmt: skip

    async def _elements_config_url(
        self, setting: ElementSetting, collection: str, *extra: str
    ) -> str:
        """Return the URL of `collection` in the Elements config that `setting` names."""
        element = _element(getattr(self._settings, setting), setting)
        return await self._environment_url("elements", "config", element, collection, *extra)

    async def _environment_url(self, api: str, *segments: str) -> str:
        """Return the URL of `segments` under `api`, in the API key's project and environment.

        The segments are checked before the project and environment are looked up, so a
        refused segment fails before any request is sent.
        """
        _check_segments(segments)
        scope = await self._key_scope()
        return self._url("v2", api, scope.project, scope.environment, *segments)

    def _url(self, *segments: str) -> str:
        """Return the API URL of the path of `segments`, each escaped as one path segment."""
        _check_segments(segments)
        path = "/".join(urllib.parse.quote(segment, safe="") for segment in segments)
        return f"{self._settings.api_url}/{path}"

    async def _elements_call(  # noqa: PLR0913 - the request parts are keyword-only
        self,
        user: str,
        operation: str,
        method: str,
        url: str,
        *,
        params: Mapping[str, str | int] | None = None,
        json_body: Mapping[str, Any] | None = None,
    ) -> object:
        """Log in to Elements as `user`, then make the call with that login's token.

        The token is fetched for this call alone, never shared between calls or users,
        and is redacted from logs and errors from the moment it arrives.
        """
        token = await self._elements_token(user)
        with redact_during_call(token):
            return await self._call(
                operation, method, url, token=token, params=params, json_body=json_body
            )

    async def _elements_token(self, user: str) -> str:
        """Return the Elements token from elements_login_as, for `user` in the tenant."""
        await self._verify_user_key(user)
        operation = "log in to Elements as the acting user"
        login = await self._call(
            operation,
            "POST",
            self._url("v2", "auth", "elements_login_as"),
            json_body={"user_id": user, "tenant_id": self._settings.tenant},
            is_login=True,
        )
        if not isinstance(login, dict):
            raise PermitApiError(operation, None, "the response is not a JSON object")
        token = login.get("element_bearer_token")
        # Even an HTTP 200 can contain an error or redirect credentials.
        if login.get("error"):
            raise PermitApiError(operation, None, "Elements login failed")
        if not isinstance(token, str) or not BEARER_TOKEN.fullmatch(token):
            raise PermitApiError(operation, None, "the response has no valid Elements token")
        return token

    async def _call(  # noqa: PLR0913 - the request parts are keyword-only
        self,
        operation: str,
        method: str,
        url: str,
        *,
        token: str | None = None,
        params: Mapping[str, str | int] | None = None,
        json_body: Mapping[str, Any] | None = None,
        service: str = _API,
        is_login: bool = False,
    ) -> object:
        """Send one request and return its JSON, or None when the body is empty.

        Args:
            operation: What the call is for, used in errors.
            method: The HTTP method.
            url: The full URL.
            token: The Bearer token; the API key when None.
            params: Query parameters.
            json_body: The JSON body; none when None.
            service: Who is called, used in errors: "Permit API" or "PDP".
            is_login: The response may contain new credentials to redact.

        Raises:
            PermitApiError: The service was unreachable or timed out, answered with a status
                outside 2xx (a redirect included), or answered with a body that is not JSON.

        """
        credential = self._settings.api_key if token is None else token
        headers = {"Authorization": f"Bearer {credential}"}
        host = _host_of(url)
        try:
            # Include waiting for capacity and the system proxy lookup in the deadline.
            async with asyncio.timeout(REQUEST_TIMEOUT_SECONDS), self._slots:
                proxy = await asyncio.to_thread(_proxy_for, url)
                async with self._current_session().request(
                    method,
                    url,
                    headers=headers,
                    params=params,
                    json=json_body,
                    proxy=proxy,
                    allow_redirects=False,
                    middlewares=(_send_put_once(operation),) if method == "PUT" else (),
                ) as response:
                    status = response.status
                    raw = await _read_body(response, operation, service)
        except TimeoutError as exc:
            raise PermitApiError(
                operation,
                None,
                f"no response from {host} within {REQUEST_TIMEOUT_SECONDS} seconds",
                service=service,
            ) from exc
        except aiohttp.ClientError as exc:
            raise PermitApiError(
                operation,
                None,
                f"could not reach {host}: {type(exc).__name__}",
                service=service,
            ) from None
        result = _decode_response(raw, operation, status, service=service, is_login=is_login)
        if method == "PUT" and result is None and status != http.HTTPStatus.NO_CONTENT:
            raise PermitApiError(operation, status, _UNCONFIRMED)
        return result

    def _current_session(self) -> aiohttp.ClientSession:
        """Return the HTTP session, opened on first use."""
        if self._session is None or self._session.closed:
            self._detach_finalizer()
            self._session = aiohttp.ClientSession(
                connector=aiohttp.TCPConnector(ssl=self._ssl),
                timeout=aiohttp.ClientTimeout(total=REQUEST_TIMEOUT_SECONDS),
                cookie_jar=aiohttp.DummyCookieJar(),
                # Proxies are chosen per request by _proxy_for; this also keeps netrc unread,
                # whose credentials would clash with the Authorization header.
                trust_env=False,
            )
            # Holds the session, not this instance, so it does not keep the instance alive.
            self._finalizer = weakref.finalize(self, _close_unawaited, self._session)
        return self._session

    def _detach_finalizer(self) -> None:
        if self._finalizer is not None:
            self._finalizer.detach()
            self._finalizer = None


def _send_put_once(operation: str) -> aiohttp.ClientMiddlewareType:
    """Prevent aiohttp from replaying a PUT after a disconnect with an unknown outcome."""

    async def send(
        request: aiohttp.ClientRequest, handler: aiohttp.ClientHandlerType
    ) -> aiohttp.ClientResponse:
        try:
            return await handler(request)
        except (aiohttp.ClientOSError, aiohttp.ServerDisconnectedError):
            raise PermitApiError(operation, None, _UNCONFIRMED) from None

    return send


async def _read_body(response: aiohttp.ClientResponse, operation: str, service: str) -> bytearray:
    """Limit decoded bytes even when the server streams or compresses its response."""
    body = bytearray()
    async for chunk in response.content.iter_chunked(64 * 1024):
        if len(body) + len(chunk) > MAX_RESPONSE_BYTES:
            message = f"the response exceeded {MAX_RESPONSE_BYTES} bytes"
            raise PermitApiError(operation, response.status, message, service=service)
        body.extend(chunk)
    return body


def _decode_response(
    raw: bytearray, operation: str, status: int, *, service: str, is_login: bool
) -> object:
    """Validate JSON and register login secrets before reporting any error."""
    success = http.HTTPStatus.OK <= status < http.HTTPStatus.MULTIPLE_CHOICES
    if success and not raw.strip():
        return None
    data = None
    if success or is_login:
        try:
            data = json.loads(
                raw.decode("utf-8"),
                object_pairs_hook=_unique_fields,
                parse_constant=_invalid_number,
            )
        except (ValueError, RecursionError):
            if success:
                raise PermitApiError(
                    operation, status, "the response is not JSON", service=service
                ) from None
    if is_login and isinstance(data, dict):
        # Even a refused login can contain new credentials.
        for key in ("element_bearer_token", "token"):
            secret = data.get(key)
            if isinstance(secret, str) and secret:
                redact_recent(secret)
    if not success:
        # Neither the upstream reason phrase nor the body has passed our scope checks.
        detail = http.client.responses.get(status, "unexpected HTTP status")
        raise PermitApiError(operation, status, detail, service=service)
    return data


def _unique_fields(fields: list[tuple[str, object]]) -> dict[str, object]:
    """Never let a second 'allow' or token silently override the first."""
    result = dict(fields)
    if len(result) != len(fields):
        msg = "Duplicate JSON field"
        raise ValueError(msg)
    return result


def _invalid_number(_value: str) -> None:
    msg = "Invalid JSON number"
    raise ValueError(msg)


def _close_unawaited(session: aiohttp.ClientSession) -> None:
    """Close `session` without its event loop: a PermitApi was dropped without `aclose()`.

    aiohttp 3.14 has no public synchronous close: `ClientSession.close()` is a coroutine,
    and `BaseConnector.close()` schedules a task on the loop and warns when it is not
    awaited. `BaseConnector._close()` is what aiohttp's own `BaseConnector.__del__` calls
    at garbage collection: it cancels the connector's pending DNS lookups and cleanup
    handles, and closes every pooled and acquired connection's transport, without
    awaiting anything, and it does nothing on a connector already closed. A closed
    connector is a closed session, so neither the session nor the connector then warns
    that it was left unclosed. When the loop is already closed, `_close()` only marks the
    connector closed: asyncio cannot close a transport without its loop, and reports each
    one it left open when it is collected. Like aiohttp's `__del__`, it runs in whichever
    thread collects the instance.
    """
    connector = session.connector
    if connector is not None:
        # The synchronous close aiohttp's own __del__ uses; there is no public one.
        connector._close()  # noqa: SLF001


def _element(value: str | None, setting: str) -> str:
    """Return the configured element `value` of `setting`.

    The tools of an element are registered only when it is set, so this fails only for a
    direct call that bypasses them.

    Raises:
        PermitApiError: The element is not set.

    """
    if value is None:
        operation = f"use the {setting.replace('_', ' ')}"
        raise PermitApiError(operation, None, f"{ENV_VARS[setting]} is not set.")
    return value


def _check_segments(segments: Iterable[str]) -> None:
    r"""Refuse a path segment that would change the path even when escaped.

    Raises:
        PermitApiError: A segment is empty, "." or "..", or contains "/" or "\".

    """
    operation = "build the request path"
    for segment in segments:
        if segment in {"", ".", ".."} or "/" in segment or "\\" in segment:
            raise PermitApiError(
                operation,
                None,
                "Invalid ID or key in a request path (empty, '.', "
                "'..', and values containing '/' or '\\' are refused); nothing was sent.",
            )


def _host_of(url: str) -> str:
    """Return the host of `url` and its port, if it has one, for error messages."""
    parts = urllib.parse.urlsplit(url)
    host = parts.hostname or ""
    if ":" in host:
        host = f"[{host}]"
    return f"{host}:{parts.port}" if parts.port is not None else host


def _proxy_for(url: str) -> str | None:
    """Return the proxy the environment or system settings name for `url`, or None.

    It blocks: on some systems the bypass check resolves host names.
    """
    parts = urllib.parse.urlsplit(url)
    if parts.scheme == "http" and is_loopback(parts):
        return None
    proxies = urllib.request.getproxies()
    proxy = proxies.get(parts.scheme)
    host = parts.hostname
    if proxy is None or not host:
        return proxy
    if exclusions := proxies.get("no"):
        if ":" in host:
            # urllib splits a final numeric IPv6 group as a port on an unbracketed host.
            if any(entry.strip().lower() == host for entry in exclusions.split(",")):
                return None
            host = f"[{host}]"
        port = parts.port
        if port is None:
            port = 443 if parts.scheme == "https" else 80
        host = f"{host}:{port}"
    return None if urllib.request.proxy_bypass(host) else proxy


def _without_none(values: Mapping[str, _T | None]) -> dict[str, _T]:
    return {key: value for key, value in values.items() if value is not None}
