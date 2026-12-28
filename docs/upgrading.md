# Coming from 1.x

2.0 is not a new version of the same server. It was written from scratch for another purpose, and
does not replace a 1.x that is in use:

| | 1.x | 2.0 |
| --- | --- | --- |
| Who it is for | The end users of your application | The members of your Permit workspace |
| What it is about | One type of resource in one tenant: check a permission, ask for access, approve a request | The workspace: read and change its policy, users, tenants and environments, and ask for decisions |
| Who a call acts as | The user whom your application or `PERMIT_MCP_USER` names | The member who signed in, or the API key. [Nothing else can be named](security-model.md#who-a-call-acts-as) |
| How it runs | A Python command over stdio, or a library in your own Python server | One Go command, over stdio or [over HTTP with sign-in](operating.md) |

## Stay on 1.x

Stay when any of these is true:

- Your end users ask for access or for the approval of an operation through it, or approve such
  requests. 2.0 has no tool for that, and
  [says why](security-model.md#what-no-tool-offers).
- Your application calls `create_server`, or puts the tools into a server of its own. 2.0 is a
  command and no library.
- Your agent must not get to see more than one type of resource in one tenant. 2.0 has no such
  setting: the permissions of the member or of the API key are what narrows it.

1.x is on the [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1), with its
own documentation. [SECURITY.md](../SECURITY.md) says which versions are supported.

## Move to 2.0

2.0 is for you when you used 1.x to look into a workspace, in its mode `discovery` or `mixed`:

| 1.x | 2.0 |
| --- | --- |
| `get_permit_scope` | `whoami` |
| `list_permit_catalog`, `get_permit_object`, `list_role_assignments` | `read`, with an operation that `search_operations` finds |
| `check_permission` | `check`, which takes the user that the question is about |
| `list_resource_instances` | `read`, with the operation `list_resource_instances` |

Set it up as [a new server](../README.md#connect-a-client), and do not carry the configuration of 1.x
over:

- `PERMIT_API_KEY`, `PERMIT_API_URL` and `PERMIT_PDP_URL` have the same names. With a
  `PERMIT_API_URL` of your own, 2.0 does not start without `PERMIT_PDP_URL`: 1.x asked the PDP of
  Permit's cloud then. 2.0 takes an `http` URL to another machine only with
  `PERMIT_MCP_ALLOW_PLAIN_HTTP=true`, also for the PDP. In 2.0 the tools can do what the key can,
  writes included, so use one with no more access than the agent needs. Only `permit-mcp stdio`
  takes it.
- 2.0 does not read `PERMIT_MCP_USER`, `PERMIT_MCP_MODE`, `PERMIT_DISCOVERY_API_KEY`,
  `PERMIT_RESOURCE`, `PERMIT_TENANT` and the settings of Elements. It says nothing when they are set.
- The command needs a word after it: `permit-mcp stdio` or `permit-mcp http`.

Both commands are named `permit-mcp`. To use both, give each its full path in the configuration of
the MCP client, and another name there.
