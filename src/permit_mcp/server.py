"""Register Permit access request and operation approval tools with FastMCP."""

import os
import ssl
from collections.abc import Collection
from typing import cast
from urllib.parse import quote

import aiohttp.connector
import certifi
import httpx
from dotenv import load_dotenv
from mcp.server.fastmcp import FastMCP
from mcp.server.fastmcp.exceptions import ToolError
from permit import Permit
from permit.exceptions import PermitError

load_dotenv()


# CVE-2026-111943 (PER-17672): the permit SDK opens aiohttp sessions with no SSL context, so
# aiohttp verifies with its module default, built by ssl.create_default_context(). That loads
# the platform's trust store (OpenSSL's default file and directory, and on Windows the system
# stores too), which can still trust the compromised eMudhra intermediate CAs. Replace it with a
# context built the way httpx builds its own: SSL_CERT_FILE, else SSL_CERT_DIR, else certifi.
# aiohttp reads the default on every request, so it doesn't matter what imported aiohttp first.
def _verified_context() -> ssl.SSLContext:
    if os.environ.get("SSL_CERT_FILE", ""):
        context = ssl.create_default_context(cafile=os.environ["SSL_CERT_FILE"])
    elif os.environ.get("SSL_CERT_DIR", ""):
        context = ssl.create_default_context(capath=os.environ["SSL_CERT_DIR"])
    else:
        context = ssl.create_default_context(cafile=certifi.where())
    context.set_alpn_protocols(("http/1.1",))  # as aiohttp sets on its own default
    return context


def _pin_aiohttp_trust_store() -> None:
    # A private name: fail loudly if an aiohttp upgrade drops it, rather than silently verify
    # against the platform's store again.
    if not hasattr(aiohttp.connector, "_SSL_CONTEXT_VERIFIED"):
        raise RuntimeError(
            "aiohttp.connector._SSL_CONTEXT_VERIFIED is gone, so the permit SDK's calls would "
            "verify against the platform trust store (CVE-2026-111943, PER-17672)"
        )
    # aiohttp exposes no public setter for sessions created by the SDK.
    aiohttp.connector._SSL_CONTEXT_VERIFIED = _verified_context()  # noqa: SLF001


# After load_dotenv(), so an SSL_CERT_FILE or SSL_CERT_DIR from .env applies here as it does to
# httpx, which reads them when each client is built.
_pin_aiohttp_trust_store()


def _required(name: str) -> str:
    value = os.getenv(name, "").strip()
    if not value:
        raise ToolError(f"Set {name} before using this Permit tool.")
    return value


def _segment(value: str) -> str:
    if value in {"", ".", ".."}:
        raise ToolError("Expected a non-empty Permit ID or key.")
    return quote(value, safe="")


def create_permit_client() -> Permit:
    """Build the SDK client with the same endpoint and trust store as MCP tools."""
    url = httpx.URL(os.getenv("PERMIT_API_URL", "https://api.permit.io"))
    if url.scheme != "https" or not url.host or url.userinfo or url.query or url.fragment:
        raise ToolError(
            "Set PERMIT_API_URL to an HTTPS URL without credentials, query or fragment."
        )
    return Permit(
        pdp=os.getenv("PERMIT_PDP_URL", "https://cloudpdp.api.permit.io"),
        api_url=str(url).rstrip("/"),
        token=_required("PERMIT_API_KEY"),
    )


def _json(response: httpx.Response) -> object:
    try:
        return response.json()
    except ValueError:
        raise ToolError("Permit returned invalid JSON.") from None


class PermitServer:
    """Expose the selected Permit tools on an existing MCP server."""

    def __init__(self, mcp: FastMCP, exclude_tools: Collection[str] | None = None) -> None:
        """Register all tools except the names in exclude_tools."""
        self.mcp = mcp
        self.exclude_tools = exclude_tools or []
        self.permit = create_permit_client()
        self._url = self.permit.config.api_url
        self._key = self.permit.config.token
        self._tenant = os.getenv("TENANT", "default")
        self._resource = os.getenv("RESOURCE_KEY")
        self.register_tools()

    def register_tools(self) -> None:
        """Expose the same method signatures to MCP clients and Python callers."""
        for tool in (
            self.list_resource_instances,
            self.create_access_request,
            self.list_access_requests,
            self.approve_access_request,
            self.deny_access_request,
            self.create_operation_approval,
            self.list_operation_approvals,
            self.approve_operation_approval,
            self.deny_operation_approval,
        ):
            if tool.__name__ not in self.exclude_tools:
                self.mcp.tool()(tool)

    def _base(self, kind: str) -> str:
        project = _segment(_required("PROJECT_ID"))
        environment = _segment(_required("ENV_ID"))
        return f"{self._url}/v2/{kind}/{project}/{environment}"

    def _access(self, user_id: str) -> str:
        config = _segment(_required("ACCESS_ELEMENTS_CONFIG_ID"))
        return (
            f"{self._base('facts')}/access_requests/{config}"
            f"/user/{_segment(user_id)}/tenant/{_segment(self._tenant)}"
        )

    def _operations(self) -> str:
        config = _segment(_required("OPERATION_ELEMENTS_CONFIG_ID"))
        return f"{self._base('elements')}/config/{config}/operation_approval"

    async def _login(self, user_id: str) -> str:
        try:
            login = await self.permit.elements.login_as(user_id, self._tenant)
        except (PermitError, aiohttp.ClientError, ValueError, TimeoutError):
            raise ToolError("Permit Elements login failed. Check the user and tenant.") from None
        # The Permit 2.x response permits extra fields. Only the Elements bearer
        # token authorizes approval calls. Never substitute the server API key.
        token = getattr(login, "element_bearer_token", None)
        if not isinstance(token, str) or not token.strip():
            raise ToolError("Permit Elements login returned no bearer token.")
        return token

    async def _request(
        self,
        method: str,
        url: str,
        *,
        user_id: str | None = None,
        params: dict[str, str | int | None] | None = None,
        payload: dict[str, object] | None = None,
    ) -> httpx.Response:
        token = self._key if user_id is None else await self._login(user_id)
        query = {key: value for key, value in (params or {}).items() if value is not None}
        try:
            async with httpx.AsyncClient() as client:
                response = await client.request(
                    method,
                    url,
                    headers={"Authorization": f"Bearer {token}"},
                    params=query,
                    json=payload,
                )
        except httpx.HTTPError:
            raise ToolError(
                f"Permit {method} failed. Check the API endpoint and connection."
            ) from None
        if not response.is_success:
            raise ToolError(f"Permit {method} failed with HTTP {response.status_code}.")
        return response

    def _details(self, instance: str | int | None) -> dict[str, object]:
        details: dict[str, object] = {"tenant": self._tenant, "resource": self._resource}
        if instance is not None:
            details["resource_instance"] = instance
        return details

    async def _items(self, response: httpx.Response) -> list[dict[str, object]]:
        body = _json(response)
        items = body.get("data") if isinstance(body, dict) else None
        if not isinstance(items, list) or not all(isinstance(item, dict) for item in items):
            raise ToolError("Expected a list of requests in the Permit response.")
        for item in items:
            user_id = item.get("requesting_user_id")
            if user_id:
                try:
                    item["requesting_user"] = await self.permit.api.users.get_by_id(user_id)
                except (PermitError, aiohttp.ClientError, ValueError, TimeoutError):
                    raise ToolError("Could not load the requesting Permit user.") from None
        return cast("list[dict[str, object]]", items)

    async def list_resource_instances(self, page: int = 1, per_page: int = 100) -> object:
        """List resource instance IDs and keys for the configured tenant and resource.

        Args:
            page: One-based page number.
            per_page: Number of results per page, up to 100.
        """
        response = await self._request(
            "GET",
            f"{self._base('facts')}/resource_instances",
            params={
                "tenant": self._tenant,
                "resource": self._resource,
                "page": page,
                "per_page": per_page,
            },
        )
        return _json(response)

    async def create_access_request(
        self,
        user_id: str,
        role: str,
        reason: str,
        resource_instance: str | int | None = None,
    ) -> str:
        """Request a role for a user, optionally on a specific resource instance."""
        details = self._details(resource_instance)
        details["role"] = role
        await self._request(
            "POST",
            self._access(user_id),
            payload={"access_request_details": details, "reason": reason},
        )
        return "Your request has been successfully sent"

    # Keep the six existing MCP parameters in the public schema.
    async def list_access_requests(  # noqa: PLR0913
        self,
        user_id: str,
        status: str | None = None,
        role: str | None = None,
        resource_instance: str | int | None = None,
        page: int | None = 1,
        *,
        per_page: int | None = 30,
    ) -> list[dict[str, object]]:
        """List access requests for a user, filtered by status, role or resource instance."""
        response = await self._request(
            "GET",
            self._access(user_id),
            params={
                "status": status,
                "role": role,
                "resource": self._resource,
                "resource_instance_id": resource_instance,
                "page": page,
                "per_page": per_page,
            },
        )
        return await self._items(response)

    async def _review(
        self,
        url: str,
        comment: str | None,
        *,
        user_id: str | None = None,
    ) -> None:
        payload: dict[str, object] = (
            {"reviewer_comment": comment} if comment not in (None, "") else {}
        )
        await self._request("PUT", url, user_id=user_id, payload=payload)

    async def approve_access_request(
        self,
        user_id: str,
        access_request_id: str,
        reviewer_comment: str | None = None,
    ) -> str:
        """Approve an access request as the reviewing user."""
        await self._review(
            f"{self._access(user_id)}/{_segment(access_request_id)}/approve",
            reviewer_comment,
        )
        return "Access request approved successfully."

    async def deny_access_request(
        self,
        user_id: str,
        access_request_id: str,
        reviewer_comment: str | None = None,
    ) -> str:
        """Deny an access request as the reviewing user."""
        await self._review(
            f"{self._access(user_id)}/{_segment(access_request_id)}/deny",
            reviewer_comment,
        )
        return "Access request denied successfully."

    async def create_operation_approval(
        self,
        user_id: str,
        reason: str,
        resource_instance: str | int | None = None,
    ) -> str:
        """Request approval to perform a one-time operation."""
        await self._request(
            "POST",
            self._operations(),
            user_id=user_id,
            payload={"access_request_details": self._details(resource_instance), "reason": reason},
        )
        return "Operation approval request created successfully."

    async def list_operation_approvals(
        self,
        user_id: str,
        status: str | None = None,
        resource_instance: str | int | None = None,
        page: int | None = 1,
        per_page: int | None = 30,
    ) -> list[dict[str, object]]:
        """List one-time operation requests for a user, with optional filters."""
        response = await self._request(
            "GET",
            self._operations(),
            user_id=user_id,
            params={
                "element_id": _required("OPERATION_ELEMENTS_CONFIG_ID"),
                "resource": self._resource,
                "status": status,
                "resource_instance": resource_instance,
                "page": page,
                "per_page": per_page,
            },
        )
        return await self._items(response)

    async def approve_operation_approval(
        self,
        user_id: str,
        operation_approval_id: str,
        reviewer_comment: str | None = None,
    ) -> str:
        """Approve a one-time operation request as the reviewing user."""
        await self._review(
            f"{self._operations()}/{_segment(operation_approval_id)}/approve",
            reviewer_comment,
            user_id=user_id,
        )
        return "Operation approval request approved successfully."

    async def deny_operation_approval(
        self,
        user_id: str,
        operation_approval_id: str,
        reviewer_comment: str | None = None,
    ) -> str:
        """Deny a one-time operation request as the reviewing user."""
        await self._review(
            f"{self._operations()}/{_segment(operation_approval_id)}/deny",
            reviewer_comment,
            user_id=user_id,
        )
        return "Operation approval request denied successfully."


def main() -> None:
    """Run the Permit MCP server over stdio."""
    server = PermitServer(FastMCP("permit_mcp_server"))
    server.mcp.run(transport="stdio")


if __name__ == "__main__":
    main()
