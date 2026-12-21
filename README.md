# Permit.io Access Request MCP Server

This [MCP](https://modelcontextprotocol.io) server lets AI applications use
[Permit.io](https://www.permit.io) on behalf of the signed-in user. With both Elements
configured, standard mode offers [14 tools](#tools). Trusted operators can run a separate
[read-only discovery server](#read-only-discovery) with four tools.

- **Permissions and resources** — check an action or list resource instances.
- **Access requests** — request a role, list requests, or cancel your own.
  Reviewers can look up a request by ID and approve or deny it.
- **Operation approvals** — request one-time approval, list requests, look one up by ID, or
  cancel your own. Reviewers can approve or deny an operation.

Reviewers can also decide requests in your application or in Permit’s
[embeddable Elements](https://docs.permit.io/embeddable-uis/overview).

Upgrading from the 0.1 server? Read the
[upgrade guide](https://github.com/permitio/permit-mcp/blob/main/docs/upgrade-to-1.0.md).

## How a call reaches Permit

This diagram shows standard mode. [Discovery](#read-only-discovery) uses only `GET` requests
with the server's API key.

```mermaid
flowchart LR
    subgraph host["Host application"]
        direction TB
        stdio["Local client<br/>one user per process"]
        http["HTTP client<br/>verified bearer token"]
        app["Embedded client<br/>authenticated session"]
    end
    subgraph server["Permit MCP"]
        direction TB
        identity["Resolve the acting user"]
        tools["Validate tool arguments"]
        api["Shared HTTP session<br/>environment and tenant"]
        tools --> identity --> api
    end
    subgraph permit["Permit"]
        direction TB
        elements["Elements<br/>Look up or cancel role requests<br/>Manage operation approvals"]
        facts["Facts<br/>List resource instances<br/>Create, list or review role requests"]
        pdp["PDP<br/>permission checks"]
    end
    stdio -->|configured user| tools
    http -->|token subject| tools
    app -->|host resolver| tools
    api -->|Elements token| elements
    api -->|environment key| facts
    api -->|acting user and action| pdp
    classDef boundary fill:#19334d,stroke:#6196bf,color:#fff
    classDef service fill:#155e56,stroke:#41b69e,color:#fff
    class identity,tools,api boundary
    class elements,facts,pdp service
```

## Who the acting user is

The server binds the acting user in code. A prompt or tool argument cannot change that
identity. In discovery mode the caller must be identified, and the server reads with its
own API key. The optional user filter in a grant search selects a recipient.

In standard mode, bind the exact Permit user key. For a UUID-shaped key, the server needs permission
to read users. Before an Elements login or a user-specific facts request it checks that
the key resolves to the intended user and refuses ambiguous ID matches.

How the server learns the acting user depends on how it runs:

| Deployment | Acting user |
| --- | --- |
| `permit-mcp` command over stdio | `PERMIT_MCP_USER`, for every call. One process serves one person. |
| HTTP host with MCP authentication | `access_token_subject()`: the `subject` of the access token the host's `TokenVerifier` verified. `create_server(auth=..., token_verifier=...)` uses it by default. |
| Host that embeds the tools | The host's own identity resolver, an async function that returns the caller's Permit user key. |

The access-request and operation-approval tools act in Permit as the acting user, so Permit
applies that user's Elements permissions: a reviewer must be allowed to review, and nobody approves
their own access request. `check_permission` asks the PDP about the acting user.
`list_resource_instances` lists with the server's API key, so its result is not filtered by the
acting user's permissions; it still fails when the caller cannot be identified.

When the caller cannot be identified, the call fails before anything is sent to Permit.

## Quick start

Use Python 3.11 to 3.15 and [uv](https://docs.astral.sh/uv/) 0.13.4 or newer.

Have these Permit settings ready for standard mode.

- An environment-level [API key](https://docs.permit.io/overview/use-the-permit-api-and-sdk#obtain-your-api-key).
- The key of the resource type the tools manage, such as `documents`.
- A [User Management element](https://docs.permit.io/embeddable-uis/element/user-management) for
  access requests, an
  [Approval Management element](https://docs.permit.io/embeddable-uis/element/approval-management)
  for operation approvals, or both.
- The key of the Permit user the server acts as.

Start the server from PyPI with `uvx`.

```shell
PERMIT_API_KEY=permit_key_... PERMIT_RESOURCE=documents \
PERMIT_ACCESS_REQUEST_ELEMENT=<element-id> PERMIT_MCP_USER=alice \
uvx permit-mcp
```

The server speaks MCP over stdio, so an MCP client usually starts it. For
[Claude Desktop](https://claude.ai/download), add this to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "permit": {
      "command": "uvx",
      "args": ["permit-mcp"],
      "env": {
        "PERMIT_API_KEY": "permit_key_...",
        "PERMIT_RESOURCE": "documents",
        "PERMIT_ACCESS_REQUEST_ELEMENT": "<user-management-element-id>",
        "PERMIT_OPERATION_APPROVAL_ELEMENT": "<approval-management-element-id>",
        "PERMIT_MCP_USER": "alice"
      }
    }
  }
}
```

The server does not read a `.env` file. Set the variables in the client's `env` block, or in the
environment of the process.

### Run from a clone

```shell
git clone https://github.com/permitio/permit-mcp
cd permit-mcp
uv sync --locked
cp .env.example .env    # then fill it in
uv run --env-file .env permit-mcp
```

For Claude Desktop, use `"command": "uv"` and
`"args": ["run", "--directory", "/ABSOLUTE/PATH/TO/permit-mcp", "permit-mcp"]`, with the same
`env` block.

## Configuration

The `permit-mcp` command reads these environment variables. An empty variable counts as unset.

| Variable | Default | Meaning |
| --- | --- | --- |
| `PERMIT_API_KEY` | required | Use an environment key for standard mode. Discovery also accepts project and organization keys. |
| `PERMIT_MCP_MODE` | `standard` | Use `discovery` for the four read-only operator tools. |
| `PERMIT_RESOURCE` | required | Standard mode only. Key of the managed resource type, such as `documents`. |
| `PERMIT_MCP_USER` | unset | Fixed user key required by the command in both modes. |
| `PERMIT_ACCESS_REQUEST_ELEMENT` | unset | ID or key of the User Management element. Set it to register the access-request tools. |
| `PERMIT_OPERATION_APPROVAL_ELEMENT` | unset | ID or key of the Approval Management element. Set it to register the operation-approval tools. |
| `PERMIT_TENANT` | `default` | Key of the tenant for standard mode. |
| `PERMIT_API_URL` | `https://api.permit.io` | Base URL of the Permit API. |
| `PERMIT_PDP_URL` | `https://cloudpdp.api.permit.io` | Base URL of the PDP that answers `check_permission`: the cloud PDP, or a [container PDP](https://docs.permit.io/how-to/deploy/deploy-to-production/#installing-the-pdp). |

Standard mode requires at least one of the two element variables. A missing or invalid value stops the
command with exit status 2 and a message that names the variable.

Use HTTPS for `PERMIT_API_URL` unless it points to `localhost` or a loopback IP. A container
PDP can use HTTP on a trusted network, but the request carries the environment key. Loopback
HTTP connections bypass proxies. For other connections, the server uses `HTTP_PROXY`,
`HTTPS_PROXY` and `NO_PROXY` or the system settings. It never reads a netrc file.

Logs go to stderr because stdout carries the protocol. The server redacts API keys and
Elements tokens from logs and error messages.

## Tools

In standard mode with both Elements, **6 tools read state and 8 write it**. Either Element alone
gives you 8 tools, including `list_resource_instances` and `check_permission`. A host can
[exclude individual tools](#embedding-the-tools).

The table shows the usual call order. See [API paths and credentials](#api-paths-and-credentials)
for the endpoints and login steps. **Mode** describes the effect of the tool. For example,
the policy decision point (PDP) accepts a `POST` for a read-only check. Descriptions are the
first sentence the model sees for `PERMIT_RESOURCE=documents` in the default tenant.

| Tool | Mode | Permit API calls | Description |
| --- | --- | --- | --- |
| `list_resource_instances` | Read | Facts `GET` | List the instances of the 'documents' resource type in tenant 'default', with the ID and key of each. |
| `check_permission` | Read | PDP `POST` | Ask Permit whether the acting user may perform an action on the 'documents' resource type in tenant 'default', or on one instance of it (the instance key, not the ID). |
| `create_access_request` | Write | Facts `POST` | Request a role on the 'documents' resource type in tenant 'default', or on one instance of it. |
| `list_access_requests` | Read | Facts `GET` | List the access requests of this server's access request element that Permit shows the acting user, each with the requesting user's email and name. |
| `get_access_request` | Read | Elements `GET` | Get an access request by ID as a reviewer. |
| `approve_access_request` | Write | Elements `GET` → Facts `PUT` | Approve an access request, which grants the requested role. |
| `deny_access_request` | Write | Elements `GET` → Facts `PUT` | Deny an access request. |
| `cancel_access_request` | Write | Elements `GET` → Elements `PUT` | Cancel an access request. |
| `create_operation_approval` | Write | Elements `POST` | Request one-time approval for an operation on the 'documents' resource type in tenant 'default', or on one instance of it. |
| `list_operation_approvals` | Read | Elements `GET` | List the operation approval requests on the 'documents' resource type in tenant 'default' that Permit shows the acting user, each with the requesting user's email and name. |
| `get_operation_approval` | Read | Elements `GET` | Get an operation approval by ID as its requester or a reviewer. |
| `approve_operation_approval` | Write | Elements `GET` → Elements `PUT` | Approve an operation approval request. |
| `deny_operation_approval` | Write | Elements `GET` → Elements `PUT` | Deny an operation approval request. |
| `cancel_operation_approval` | Write | Elements `GET` → Elements `PUT` | Cancel an operation approval request. |

### API paths and credentials

For a **role**, set `PERMIT_ACCESS_REQUEST_ELEMENT` to the **User Management** Element ID or
key. A reviewer can see the same access request in that Element or through MCP.
For a **single action**, set `PERMIT_OPERATION_APPROVAL_ELEMENT` to the **Approval Management**
Element ID or key. Neither workflow requires embedding an iframe.

| Target | Path under `PERMIT_API_URL` |
| --- | --- |
| Facts · resource instances | `/v2/facts/{project}/{env}/resource_instances` |
| Facts · access requests | `/v2/facts/{project}/{env}/access_requests/{element}/user/{user}/tenant/{tenant}` |
| Elements · access requests | `/v2/elements/{project}/{env}/config/{element}/access_requests` |
| Elements · operation approvals | `/v2/elements/{project}/{env}/config/{element}/operation_approval` |

Create and list use the collection path. A lookup appends `/{id}`. A decision appends
`/{id}/approve`, `/{id}/deny` or `/{id}/cancel` to the **write** API's collection path.
Only `check_permission` goes to `PERMIT_PDP_URL`, at `POST /allowed`.

- **Facts and PDP** use the environment API key. The server learns the project and environment
  from `GET /v2/api-key/scope` on the first call that needs them. In a Facts access request
  URL, `{user}` is the caller, so a review uses the reviewer's key.
- **Elements** request and approval calls each use a fresh bearer token. The server exchanges
  the environment key, acting user and tenant for that token at `POST /v2/auth/elements_login_as`.
  An Elements read followed by an Elements write requires two logins.

The examples below omit login and metadata exchanges. Each client call uses the identity of
the signed-in user.

### Find a document and check access

Alice wants to edit `doc-1`. The inventory uses the server's credentials, so finding the
document tells Alice its key. Only the permission check tells her whether she can edit it.

```mermaid
sequenceDiagram
    actor A as Alice
    participant M as Permit MCP
    participant P as Permit
    A->>M: list_resource_instances
    M->>P: Facts GET resource_instances
    P-->>M: Document IDs and keys
    M-->>A: Page including doc-1
    A->>M: check_permission for edit on doc-1
    M->>P: PDP POST /allowed for Alice, edit, doc-1
    P-->>M: allow = false
    M-->>A: allowed = false
```

### Request a role

Alice asks for the `editor` role on `doc-1` and gives a reason. A reviewer finds the
pending request and opens it. The Facts and Elements APIs refer to the same request ID.

```mermaid
sequenceDiagram
    participant C as MCP clients
    participant M as Permit MCP
    participant P as Permit API
    Note over C,M: Alice requests the editor role
    C->>M: create_access_request
    M->>P: Facts POST for editor on doc-1
    P-->>M: Pending request with ID
    M-->>C: created + access_request
    Note over C,M: The reviewer opens Alice's request
    C->>M: list_access_requests
    M->>P: Facts GET as reviewer
    P-->>M: Visible requests
    M-->>C: data including request ID
    C->>M: get_access_request
    M->>P: Elements GET by ID
    P-->>M: Request and reason
    M-->>C: access_request
```

### Request approval for one operation

Alice wants to export `doc-1` once. She gives a reason and can check the status by ID.
If the reviewer approves, Permit grants the `_Approved_` role on `doc-1`. The application
must check `operate` before running the export and remove the role to enforce single use.

```mermaid
sequenceDiagram
    participant C as MCP clients
    participant M as Permit MCP
    participant E as Elements
    Note over C,M: Alice asks to export doc-1
    C->>M: create_operation_approval
    M->>E: POST for doc-1 with export reason
    E-->>M: Pending approval with ID
    M-->>C: created + operation_approval
    Note over C,M: The reviewer checks the queue
    C->>M: list_operation_approvals
    M->>E: GET pending approvals
    E-->>M: Visible approvals
    M-->>C: data including approval ID
    Note over C,M: Alice checks the status
    C->>M: get_operation_approval
    M->>E: GET by ID
    E-->>M: Current approval record
    M-->>C: operation_approval
```

### Approve, deny or cancel

Use the UUID from a creation or list result. The reviewer can approve or deny either request.
Alice can cancel her own pending request. The server reads the record again before every
decision, even if the caller just opened it.

```mermaid
sequenceDiagram
    actor C as Caller
    participant M as Permit MCP
    participant P as Permit API
    C->>M: Approve, deny or cancel by ID
    M->>P: Elements GET by ID as caller
    P-->>M: Request, scope and status
    Note over M: Verify ID, scope and status
    alt Cannot verify a pending request
        M-->>C: Error without a write
    else Approve or deny a role request
        M->>P: Facts PUT approve or deny
        P-->>M: Decision confirmed
        M-->>C: approved or denied
    else Withdraw a role request
        M->>P: Elements PUT cancel
        P-->>M: Cancellation confirmed
        M-->>C: canceled
    else Review or withdraw an operation request
        M->>P: Elements PUT approve, deny or cancel
        P-->>M: Decision confirmed
        M-->>C: approved, denied or canceled
    end
```

Permit checks the caller's authority to make the change. Approving Alice's role request
assigns her the role. Her application should check `edit` again before saving the document.
If a response is lost, check the request's status before trying again.

For an instance-based request, pass the same `resource_instance` key or ID to
`cancel_access_request` that you supplied when creating it. If Permit restricts the single
lookup to reviewers, the server falls back to Facts `GET` and searches up to five pages of
100 pending requests visible to the requester. It refuses the cancellation if it cannot
verify the request.

### Read a single request

The two request lists return a `data` array. Use `page` and `per_page` to retrieve more
results. The server omits totals because Permit can count requests outside the user's scope.

When you already have a request ID, use `get_access_request` with `access_request_id` or
`get_operation_approval` with `operation_approval_id`. Both accept UUIDs. The result wraps
the record in `access_request` or `operation_approval`. A lookup does not change its status.

Before creating a request, the server resolves the configured scope. It reports success only
when Permit returns a pending record with a valid ID in that scope. If the result is uncertain,
list the requests before retrying to avoid duplicates.

The server checks each returned request against the configured environment, tenant, element
and resource. It rejects a page if any record falls outside that scope. The environment key
needs read access to element, tenant and resource metadata to resolve their IDs. A tenant-wide
role uses the built-in tenant resource. Standard mode caches scope IDs for the session. Restart
the session after changing an element or replacing a tenant or resource.

### What `check_permission` evaluates

`check_permission` sends the acting user, the action and the resource type (or one instance, by
key) in the configured tenant to `PERMIT_PDP_URL`, with an empty context. It returns
`allowed: true` or `false`. On the cloud PDP, RBAC and ReBAC policies are evaluated; a permission
that only an ABAC policy grants comes back false. To evaluate ABAC policies, run a container PDP
and set `PERMIT_PDP_URL` to it.

## Read-only discovery

Start a separate `permit-mcp` process for a trusted operator. Set `PERMIT_MCP_MODE=discovery`,
`PERMIT_API_KEY` and `PERMIT_MCP_USER`. No Element or resource setting is needed. Discovery
exposes only the four tools below, even when the shell has standard-mode settings.

**Every discovery call requires an identity, but the server's API key determines what it can
read.** `PERMIT_MCP_USER` supplies a fixed identity and does not authenticate HTTP requests.
For HTTP, [authenticate callers](#a-server-over-http-with-authentication) and restrict access
to trusted operators. Use the narrowest key that covers the task.
`PERMIT_TENANT` and `PERMIT_RESOURCE` do not constrain it. Grant recipients and user keys
can identify people even though the server omits profile fields and attributes.

| Tool | What it reads |
| --- | --- |
| `get_permit_scope` | Organization, project and environment IDs from the API key. Unbound levels are null. |
| `list_permit_catalog` | One page of `projects`, `environments`, `tenants`, `resources`, `roles` or `resource_instances`, selected by `kind`. |
| `get_permit_object` | One `user`, `tenant` or top-level `role` by `kind` and `key` (key or ID). Users return only ID and key. |
| `list_role_assignments` | Grants in one environment. Optional `user`, `tenant` and `role` filters select recipients and grants. |

Start with `get_permit_scope` to see which levels the API key fixes. Choose selectors
according to what you want to read.

- To list `projects`, omit both `project` and `environment`.
- To list `environments`, select only the `project`.
- For all other catalog entries, object lookups and grants, select both levels.

For each applicable level, omit the selector if the API key fixes it, or supply its exact ID.
Otherwise, pass a key or ID on every call. Discovery reads `GET /v2/api-key/scope` each time
and makes one extra metadata `GET` for each unbound level you select, even by ID. It uses the
resolved IDs for that call alone. With mcp 2.3, the server rejects the literal string `"null"`
in optional selectors and filters because the SDK would silently drop it. Use another key or ID.

For example, with an organization key, call `list_permit_catalog` three times to find the
projects, the environments in `billing` and the roles for `invoice` in `dev`.

```json
{"kind": "projects"}
```
```json
{"kind": "environments", "project": "billing"}
```
```json
{"kind": "roles", "project": "billing", "environment": "dev", "resource": "invoice"}
```

Lists return `items`, `page`, `per_page` and `may_have_more`. Pages start at 1 and default to
30 results per source (maximum 100). Continue while `may_have_more` is true, even if a
filter leaves an empty page. A full final page can lead to one empty call.

- For resources, `key_contains` filters keys on the fetched page. Results include action
  and resource-role keys.
- For roles, `resource` accepts a key or UUID. A UUID-shaped value requires an extra
  resource `GET` to resolve the key. With this filter, the server reads the same page from two
  sources and returns direct top-level permissions on that resource plus its resource
  roles. The combined result can contain up to twice `per_page` items.
- For instances, use `tenant` and `resource` to narrow the request. Unsupported filter
  combinations fail before the server contacts Permit.

## Embedding the tools

The package exports `create_server`, `PermitTools`, `Settings`, `TOOL_NAMES`, the resolvers
`bound_user` and `access_token_subject`, the `IdentityResolver` protocol, and the errors
`ConfigError` and `IdentityError`. The server runs on `MCPServer` from mcp 2. The
[API reference](https://permitio.github.io/permit-mcp/) documents each of them, and lists every
tool's input and output schemas. `TOOL_NAMES` lists all 18 names across both modes.
Standard mode offers up to 14 tools and discovery offers four. Use the names returned by
`register()` to see which tools were added to a particular server.

### A server for one user

`create_server()` builds a complete server. Without `identity=` or `token_verifier=`, it uses
`settings.user` (`PERMIT_MCP_USER`) as the caller identity for every call.

```python
from permit_mcp import Settings, create_server

settings = Settings.from_env(resource="documents")  # arguments win over the environment
server = create_server(settings, exclude_tools={"approve_access_request"})
server.run("stdio")
```

### A server over HTTP with authentication

`create_server(settings, auth=..., token_verifier=...)` passes the MCP SDK's authentication
settings and your `TokenVerifier` to `MCPServer`. The server then answers HTTP 401 to a request
without a bearer token your verifier accepts, before any tool runs or anything is sent to Permit.
Without `identity=`, `access_token_subject()` uses the verified `AccessToken`'s `subject` as the
caller's Permit user key and ignores `settings.user`. An explicit `identity=` overrides the token's
subject. Use `identity=bound_user(...)` with a verifier only when every authenticated caller
should share one Permit identity.

```python
from mcp.server.auth.provider import AccessToken
from mcp.server.auth.settings import AuthSettings
from pydantic import AnyHttpUrl

from permit_mcp import Settings, create_server


class MyTokenVerifier:
    async def verify_token(self, token: str) -> AccessToken | None:
        """Verify the token with your authorization server, or return None."""
        ...  # subject: the caller's Permit user key; resource: the URL it was issued for


server = create_server(
    Settings.from_env(),
    auth=AuthSettings(
        issuer_url=AnyHttpUrl("https://auth.example.com"),
        resource_server_url=AnyHttpUrl("https://mcp.example.com/mcp"),
        validate_token_resource=True,
    ),
    token_verifier=MyTokenVerifier(),
    exclude_tools={"approve_access_request", "deny_access_request"},
)
server.run("streamable-http")
```

`MCPServer` raises `ValueError` for `auth` without `token_verifier`, and for `token_verifier`
without `auth`.

### Tools on your own server

`PermitTools(settings, identity).register(server, exclude=...)` adds the tools to a server you
build. It returns the names it registered. The tools share one HTTP session to Permit; close it
with `aclose()` when your server shuts down.

```python
import contextlib
from collections.abc import AsyncIterator

from mcp.server.mcpserver import MCPServer

from permit_mcp import PermitTools, Settings, bound_user

tools = PermitTools(Settings.from_env(), bound_user("alice"))


@contextlib.asynccontextmanager
async def lifespan(_server: MCPServer[None]) -> AsyncIterator[None]:
    try:
        yield
    finally:
        await tools.aclose()


server = MCPServer("my-app", lifespan=lifespan)
tools.register(server, exclude={"approve_access_request", "deny_access_request"})
server.run("stdio")
```

Over streamable HTTP the lifespan runs once per process. Some transports (SSE, in-memory clients)
enter it once per connection; `create_server()` counts open connections for that reason, and
closes the session when the last one ends. A call made after `aclose()` opens a new session.
Without `aclose()`, garbage collection of the `PermitTools`, or interpreter exit, starts closing
the connections on the event loop, and aiohttp does not warn of an unclosed session. Once the loop
has closed, asyncio closes each connection only when it is collected, with a `ResourceWarning`,
so close the tools in the lifespan as above.

### Your own identity resolver

An identity resolver is an async function that takes the tool call's `Context` and returns the
caller's Permit user key. Raise `IdentityError` when the caller cannot be identified. Any other
exception, or a value that is not a non-empty string, also fails the call before anything is sent
to Permit.

```python
from typing import Any

from mcp.server.mcpserver import Context

from permit_mcp import IdentityError, Settings, create_server


async def signed_in_user(ctx: Context[Any, Any]) -> str | None:
    """Return the Permit user key of the caller, from your application's session."""
    ...


async def resolve(ctx: Context[Any, Any], /) -> str:
    user_key = await signed_in_user(ctx)
    if user_key is None:
        raise IdentityError("no signed-in user")
    return user_key


settings = Settings.from_env()
server = create_server(settings, identity=resolve)
server.run("stdio")
```

`settings.user` is not used when you pass a resolver or a `token_verifier`.

## Errors

- **Configuration.** `Settings` and `create_server()` raise `ConfigError`, with a message that
  names the setting, its variable and the fix. The `permit-mcp` command prints it to stderr as
  `permit-mcp: configuration error: ...` and exits with status 2. Messages never contain the API
  key or the value of a URL. When a 0.1 variable such as `RESOURCE_KEY` is set, the server logs
  one warning that names its replacement.
- **Bad arguments in code.** `register()` and `create_server()` raise `ValueError` for an excluded
  tool name that does not exist. `create_server()` passes on the `ValueError` of `MCPServer` for
  `auth` without `token_verifier`, or `token_verifier` without `auth`. `Settings.from_env()`
  raises `TypeError` for an unknown setting.
- **Tool calls.** A failed call returns a tool error to the model:
  - `The caller could not be identified, so nothing was sent to Permit: ...` when the resolver
    fails;
  - `Permit API call to <operation> returned HTTP <status>` or `PDP call to ...` when a service
    answers with an error. The server explains the failure without forwarding response bodies.
  - `Permit API call to <operation> failed: <reason>` when Permit is unreachable, does not answer
    within 30 seconds, or refuses the Elements login of the acting user;
  - a 404 from the PDP says to set `PERMIT_PDP_URL` to a PDP rather than the Permit API;
  - in standard mode, a scope lookup with an organization or project key fails with a message
    that the server needs an environment-level key.

  Arguments that fail validation, such as a request ID that is not a UUID, and IDs or keys that
  would change the request path (empty, `.`, `..`, or containing `/` or `\`) are refused before
  anything is sent. A redirect is an error and is not followed.

## Running a shared server

Use a verified identity for each call. In standard mode, run one server per environment and tenant.
Keep the environment key on the server. Only expose instance listing to callers who may see
the entire configured resource inventory. A successful permission check describes the decision
at that moment. Enforce authorization again where the protected operation takes place.

Each server session allows 16 concurrent outbound requests. The 30-second request timeout
includes queueing. Responses larger than 4 MiB after decoding are rejected. Use pagination
for large collections. Check the status of an interrupted write before retrying it.

TLS uses `SSL_CERT_FILE` when set, then `SSL_CERT_DIR`, then the bundled certifi trust store.
Configure a trusted CA bundle for a private endpoint. Keep certificate verification enabled.

## Best practices

The examples use the Permit SDK (`permit`), a separate package.

Give users names when you sync or create them in Permit. Permit puts each requesting user's
email and name on the items the list tools return, which makes it easier to tell who filed a
request:

```python
from permit import Permit

permit = Permit(token="permit_key_...")


async def sync_user(user_id: str, first_name: str) -> None:
    await permit.api.users.sync({"key": user_id, "first_name": first_name})
```

With a ReBAC model, if a resource instance's key is not its name, store the name as an attribute
when you create the instance, with any other information that identifies it.
`list_resource_instances` returns the attributes, so you and the model can tell instances apart:

```python
from permit import Permit

permit = Permit(token="permit_key_...")


async def create_document(document_id: str, title: str) -> None:
    await permit.api.resource_instances.create({
        "resource": "documents",
        "key": document_id,
        "tenant": "default",
        "attributes": {"name": title},
    })
```

## Deprecations

None in 1.0. A future deprecation is listed here, with the version that removes it, and in the
[changelog](https://github.com/permitio/permit-mcp/blob/main/CHANGELOG.md).

## Links

- [Access Request MCP on docs.permit.io](https://docs.permit.io/ai-security/access-request-mcp/overview)
- [API reference](https://permitio.github.io/permit-mcp/)
- [Example: a family food-ordering chat](https://github.com/permitio/permit-mcp/tree/main/examples/food-ordering-system)
- [Upgrade guide from 0.1](https://github.com/permitio/permit-mcp/blob/main/docs/upgrade-to-1.0.md)
- [Changelog](https://github.com/permitio/permit-mcp/blob/main/CHANGELOG.md)
- [Contributing](https://github.com/permitio/permit-mcp/blob/main/CONTRIBUTING.md)
- [Security policy](https://github.com/permitio/permit-mcp/blob/main/SECURITY.md)

## License

MIT. See [LICENSE](https://github.com/permitio/permit-mcp/blob/main/LICENSE).
