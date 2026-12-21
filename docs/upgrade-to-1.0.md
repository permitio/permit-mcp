# Upgrading from 0.1 to 1.0

Version 0.1 was run from a clone of this repository. Version 1.0 is published on PyPI as
`permit-mcp`. This guide lists what to change. The
[changelog](https://github.com/permitio/permit-mcp/blob/release/v1/CHANGELOG.md) lists every change.

## Who the acting user is

In 0.1, the model supplied `user_id` to the access request and operation approval tools.
`list_resource_instances` took only pagination arguments. In 1.0, code binds the caller
identity for every call. No tool takes an acting user argument.

- The `permit-mcp` command identifies every caller as `PERMIT_MCP_USER`. One process serves one
  person.
- A host that serves several people passes an identity resolver that returns each caller's Permit
  user key. See [Embedders](#embedders).

## Environment variables

| 0.1 | 1.0 |
| --- | --- |
| `PERMIT_API_KEY` | `PERMIT_API_KEY`, unchanged. Standard and mixed modes require an environment key. |
| `RESOURCE_KEY` | `PERMIT_RESOURCE` |
| `TENANT` | `PERMIT_TENANT` |
| `ACCESS_ELEMENTS_CONFIG_ID` | `PERMIT_ACCESS_REQUEST_ELEMENT` |
| `OPERATION_ELEMENTS_CONFIG_ID` | `PERMIT_OPERATION_APPROVAL_ELEMENT` |
| `PERMIT_API_URL` | `PERMIT_API_URL`, unchanged. Keep your custom HTTPS endpoint. |
| `PERMIT_PDP_URL` | `PERMIT_PDP_URL`, unchanged. `check_permission` uses it. |
| `PROJECT_ID` | Removed. Access workflows read the project from the API key. |
| `ENV_ID` | Removed. Access workflows read the environment from the API key. |
| none | `PERMIT_MCP_USER` supplies the fixed user key required by the command in all three modes. |
| none | `PERMIT_MCP_MODE` defaults to `standard`. Keep this default for existing applications. |

Use `PERMIT_MCP_MODE=mixed` to add the four discovery tools to your current server.
Keep the environment key, resource and Elements for access workflows. Set the optional
`PERMIT_DISCOVERY_API_KEY` only in mixed mode to use another key for discovery GETs.
Selecting a project or environment during discovery never redirects an access workflow.

Choose `PERMIT_MCP_MODE=discovery` for read-only access. Discovery requires a caller
identity but reads with the server's API key, which can cover an organization, project or
environment. Each call selects any required levels the key leaves unbound. `PERMIT_MCP_USER`
does not authenticate HTTP callers. Authenticate them and restrict access to operators who
may read the catalog within the key's scope.

If you set `PERMIT_API_URL` in the clone's `.env`, carry it into the client's `env` block.
Otherwise the server sends API requests to the default endpoint, `https://api.permit.io`.
Remote API endpoints require HTTPS. Only direct loopback connections may use HTTP.

In shared files, confirm that each setting belongs to permit-mcp before renaming or deleting
it. Other services may use names such as `PROJECT_ID` and `TENANT`.

1.0 ignores renamed and removed variables. When one is still set, the server logs a warning with its
replacement (unless the replacement is set too), or says that the variable is no longer needed.

## The `.env` file

0.1 loaded a `.env` file from the working directory. 1.0 does not. Put the variables in your MCP
client's `env` block, or pass the file explicitly:

```shell
uv run --env-file .env permit-mcp
```

## Claude Desktop

Before, with 0.1 run from a clone and its settings in `.env`:

```json
{
  "mcpServers": {
    "permit": {
      "command": "uv",
      "args": [
        "--directory",
        "/ABSOLUTE/PATH/TO/PARENT/FOLDER/src/permit_mcp",
        "run",
        "server.py"
      ]
    }
  }
}
```

After, with 1.0 from PyPI:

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

## Hosts that put the user in the system prompt

Some 0.1 hosts told the model who the user was in the system prompt, so that it would pass that
key as `user_id`. Remove that. 1.0 tools have no acting user argument, and the model cannot change the
acting user. Bind the identity in code instead: an identity resolver, or `access_token_subject()`
when your server uses the MCP SDK's authentication.

## Embedders

`PermitServer` and `FastMCP` are gone. Build an `MCPServer` (mcp 2.3 or later in 2.x)
and register the tools on it.

Before:

<!-- docs-check: skip, 0.1 code -->
```python
from mcp.server.fastmcp import FastMCP
from permit_mcp.server import PermitServer

mcp = FastMCP("my-app")
PermitServer(mcp, exclude_tools=["create_access_request", "create_operation_approval"])
```

After:

```python
import contextlib
from collections.abc import AsyncIterator
from typing import Any

from mcp.server.mcpserver import Context, MCPServer

from permit_mcp import PermitTools, Settings


async def resolve(ctx: Context[Any, Any], /) -> str:
    """Return the caller's Permit user key; raise IdentityError when there is none."""
    ...


tools = PermitTools(Settings.from_env(), resolve)


@contextlib.asynccontextmanager
async def lifespan(_server: MCPServer[None]) -> AsyncIterator[None]:
    try:
        yield
    finally:
        await tools.aclose()


server = MCPServer("my-app", lifespan=lifespan)
tools.register(server, exclude={"create_access_request", "create_operation_approval"})
```

Or let `create_server(settings, identity=resolve, exclude_tools=...)` build the server, with the
lifespan included. A host that runs over HTTP with the MCP SDK's authentication also passes its
`auth=` and `token_verifier=`. Without `identity=`, the access token's `subject` then identifies
the caller. The
[README](https://github.com/permitio/permit-mcp/blob/release/v1/README.md#embedding-the-tools) has
complete examples, including one over HTTP with a `TokenVerifier`.

Other changes for embedders:

- An unknown name in `exclude` raises `ValueError`.
- Review the five new standard tools and exclude any your application should not offer.
  They are `check_permission`, `get_access_request`, `get_operation_approval`,
  `cancel_access_request` and `cancel_operation_approval`.
- `TOOL_NAMES` lists all 18 names. Standard mode registers up to 14. Discovery offers only
  `get_permit_scope`, `list_permit_catalog`, `get_permit_object` and `list_role_assignments`.
  Mixed mode combines both groups. Use the return value of `register()` for the active names.
- If the caller can list their requests but cannot fetch one by ID, pass the optional
  `resource_instance` to `cancel_access_request` when canceling an instance request.
- Tools whose element is not set are not registered.
- Tool results are JSON objects; see the
  [changelog](https://github.com/permitio/permit-mcp/blob/release/v1/CHANGELOG.md#api).
- `list_access_requests` and `list_operation_approvals` return only `data`. Use `page` and
  `per_page` to request pages and remove any dependency on `total_count` or `page_count`.
  The server no longer adds `requesting_user` to each item. Read Permit's
  `requesting_user_email`, `requesting_user_first_name` and `requesting_user_last_name` on the
  item instead.
- Remove any `user_id` your own code passed to the tools.
