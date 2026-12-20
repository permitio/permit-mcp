# Permit MCP

This Python server exposes nine Permit tools over MCP. Clients can list resource instances,
create and list access requests and one-time operation approvals, and approve or deny them.

## Quick start

Use Python 3.11 or later and [uv](https://docs.astral.sh/uv/) 0.13.4 or later.
The checkout selects Python 3.13 for development.

```sh
git clone https://github.com/permitio/permit-mcp.git
cd permit-mcp
uv sync --locked --all-packages
uv run --no-sync pytest -q
cp .env.example .env
```

Set the values in `.env` before starting the server. Tests use fixtures and loopback TLS.
They require no Permit account.

| Setting | Value |
| --- | --- |
| `PERMIT_API_KEY` | An [environment key](https://docs.permit.io/overview/use-the-permit-api-and-sdk#obtain-your-api-key) |
| `PROJECT_ID`, `ENV_ID` | [Project and environment identifiers](https://docs.permit.io/api/examples/get-project-and-env#get-project-id-or-key) |
| `TENANT`, `RESOURCE_KEY` | Tenant (defaults to `default`) and resource to manage |
| `ACCESS_ELEMENTS_CONFIG_ID` | [User Management element](https://docs.permit.io/embeddable-uis/element/user-management) for access requests |
| `OPERATION_ELEMENTS_CONFIG_ID` | [Approval Management element](https://docs.permit.io/embeddable-uis/element/approval-management) for operations |
| `PERMIT_API_URL`, `PERMIT_PDP_URL` | Optional overrides for the Permit API and policy decision point |

Only use trusted endpoints. Keep the API key on the server. The MCP client can supply
a user ID and perform review actions. Connect trusted clients or authenticate users and
bind their identities in the host before forwarding tool calls.

```sh
uv run --locked python -m permit_mcp
```

The server waits for an MCP client on standard input. To launch it from Claude Desktop,
replace the checkout path in your client configuration.

```json
{
  "mcpServers": {
    "permit": {
      "command": "uv",
      "args": ["--directory", "/absolute/path/to/permit-mcp", "run", "--locked", "python", "-m", "permit_mcp"]
    }
  }
}
```

## Embed in FastMCP

Pass tool names to `exclude_tools` to omit them from registration.

```python
from mcp.server.fastmcp import FastMCP

from permit_mcp.server import PermitServer

mcp = FastMCP("my-server")
server = PermitServer(mcp, exclude_tools=["create_access_request", "create_operation_approval"])
```

Include display names when syncing users and resource instances. The list tools return
requester details and instance keys that help reviewers identify the right records.

Both HTTP clients use `SSL_CERT_FILE`, then `SSL_CERT_DIR`, then the certifi bundle.
A custom trust store replaces the bundle. Keep it current.

See the [Family Food Ordering System](https://github.com/permitio/examples/tree/main/ai-access-request-mcp)
for the maintained demo and [CONTRIBUTING.md](CONTRIBUTING.md) for development instructions.
