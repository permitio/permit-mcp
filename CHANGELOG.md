# Changelog

## 1.0.0 (2026-12-22)

The first release on PyPI. To upgrade from the 0.1 server, follow the
[upgrade guide](docs/upgrade-to-1.0.md).

### Compatibility

- Python 3.11 to 3.15. Python 3.10 is no longer supported.
- Runs on mcp 2 (`MCPServer`).
  With mcp 2 installed, the 0.1 server did not import, because it used `mcp.server.fastmcp`.
- Runtime dependencies are aiohttp, certifi, mcp and pydantic. The Permit SDK, httpx, python-dotenv and
  aiosqlite are no longer dependencies.
- Installs a `permit-mcp` command: `uvx permit-mcp`.
- Published to PyPI by the release workflow with trusted publishing. Each file on PyPI carries
  a PEP 740 attestation signed by that workflow.
- An API reference site, <https://permitio.github.io/permit-mcp/>, published with each release:
  the embedding API from its docstrings, and every tool's input and output schemas.
- The food-ordering example (`examples/food-ordering-system`) runs on 1.0: its backend signs
  the user in, and every tool, its own included, acts as that user through `bound_user`.

### API

- Set `PERMIT_MCP_MODE=mixed` to use access workflows and discovery on one trusted server.
  The optional `PERMIT_DISCOVERY_API_KEY` applies only to discovery GETs. Requests and
  permission checks stay in the configured environment and tenant.

- Set `PERMIT_MCP_MODE=discovery` for a trusted operator server with four read-only tools.
  `get_permit_scope`, `list_permit_catalog`, `get_permit_object` and `list_role_assignments`
  require a caller identity and read with the server's API key. No Elements or resource
  configuration is needed. Thanks to
  [mertemr](https://github.com/mertemr) for the original [catalog tools](https://github.com/permitio/permit-mcp/pull/4).

- `get_access_request` and `get_operation_approval` read a single request by UUID through
  the acting user's Elements session. Request listings and lookups reject out-of-scope records.

- Tool calls reject undeclared arguments before executing. The host resolves the acting user.
- Outbound requests use a per-session TLS context and a 30-second deadline including queueing.
  Each session allows 16 simultaneous requests and limits decoded responses to 4 MiB.

- Code binds the caller identity. Tools no longer take an acting user argument. The
  `permit-mcp` command requires `PERMIT_MCP_USER` in all three modes. This fixed identity does
  not authenticate HTTP requests. Hosts can supply their own identity resolver.
- Four settings now use `PERMIT_*` names. The server ignores their old names and the removed
  `PROJECT_ID` and `ENV_ID` variables. The
  [upgrade guide](docs/upgrade-to-1.0.md#environment-variables) maps each 0.1 name to its 1.0
  name. The server warns when an old name is set without its replacement.
- The server no longer loads a `.env` file.
- The server also adds `check_permission`, `cancel_access_request` and `cancel_operation_approval`.
- The access-request tools are registered only when `PERMIT_ACCESS_REQUEST_ELEMENT` is set, and
  the operation-approval tools only when `PERMIT_OPERATION_APPROVAL_ELEMENT` is set. Standard and
  mixed modes require at least one.
- Tools return JSON objects. Create, approve, deny and cancel return `status` and the request as
  Permit returns it, instead of a sentence. Request lists return scoped records in `data`
  without aggregate counts or an extra `requesting_user` field. Before approving, denying
  or canceling, the server verifies the pending request as the acting user.
  `cancel_access_request` accepts `resource_instance` for requesters with list-only access.
  Each tool lists an output schema; list items are Permit's own objects, which carry
  `requesting_user_email`, `requesting_user_first_name` and `requesting_user_last_name`.
- Tool arguments are validated: `page` is at least 1, `per_page` is 1 to 100, `status` is one of
  pending, approved, denied or canceled. `list_resource_instances` returns 30 results per page by
  default, instead of 100.
- Embedding: `PermitServer(mcp, exclude_tools=...)` is replaced by `create_server(...)` and
  `PermitTools(settings, identity).register(server, exclude=...)`, with `aclose()` to close the
  HTTP session. Hosts use `MCPServer` instead of `FastMCP`. New exports: `Settings`,
  `ConfigError`, `IdentityResolver`, `IdentityError`, `bound_user`, `access_token_subject` and
  `TOOL_NAMES`. The latter lists all 18 names across all three modes. An unknown tool name in
  `exclude` raises `ValueError`.
- `create_server()` takes the MCP SDK's `auth` settings and a `token_verifier`, and passes them
  to `MCPServer`, which then answers HTTP 401 to a request without a valid bearer token. With a
  `token_verifier` and no `identity`, the caller identity comes from the access token's subject
  (`access_token_subject()`) instead of `PERMIT_MCP_USER`.
- A configuration error stops the `permit-mcp` command with exit status 2 and a message that
  names the variable.
- The API key and Elements tokens are redacted from log records and error messages.

### Wire behaviour

- Access workflows cache the project and environment from the API key and reject organization
  and project keys when resolving scope. Discovery accepts all three key levels, reads scope
  on each call and fetches metadata for each selected level the key leaves unbound.
- The server logs in to Elements itself (`POST /v2/auth/elements_login_as`) and reads the token
  from the `element_bearer_token` field. Permit answers a failed login with HTTP 200 and an
  `error` field; the tool now reports that reason instead of sending a request without a token.
- Access request and operation approval IDs must be UUIDs. Other values are refused before
  anything is sent.
- Redirects are not followed; a redirect is an error.
- A netrc file is never read. Proxies come from `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, or
  the system settings.
- IDs and keys are escaped as single path segments. A value that would change the request path
  (empty, `.`, `..`, or containing `/` or `\`) is refused before anything is sent.
- Remote Permit API endpoints still require HTTPS. Direct loopback connections can now use HTTP.
- Requests time out after 30 seconds. Cookies are not stored. All calls share one HTTP session.
- The list tools no longer look up each requesting user (`GET /v2/facts/.../users/{id}`).
- `list_access_requests` no longer sends a `resource` filter; the element already scopes the
  listing. Bug fix: with an RBAC User Management element, it always came back empty, because
  Permit never matched that filter. `list_operation_approvals` keeps the filter: Permit's
  operation-approval listing is not scoped by the element.

### Kept on purpose

Breaks 1.0 could have made and did not:

- Standard mode offers up to 14 tools.
  Version 1.0 keeps all nine 0.1 tool names and adds five tools.
  Mixed mode adds four read-only discovery tools to the same server.
- `list_resource_instances` lists with the server's API key, as in 0.1, and is not filtered by
  the caller's permissions. It still requires an identified caller.
- Creating, listing, approving and denying access requests use the same facts routes as 0.1
  (`/v2/facts/{project}/{environment}/access_requests/{element}/user/{user}/tenant/{tenant}`),
  so Permit still applies the acting user's Elements permissions. Only the new cancel calls the
  Elements config route.
- `PERMIT_API_KEY` and `PERMIT_PDP_URL` keep their 0.1 names.
- `PERMIT_API_URL` still defaults to `https://api.permit.io`. Keep any custom HTTPS endpoint
  when moving settings out of the clone's `.env`.
