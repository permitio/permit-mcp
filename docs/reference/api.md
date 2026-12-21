# Embedding API

What the `permit_mcp` package exports, for hosts that build the server in code. The
[README](../index.md#embedding-the-tools) has complete examples, and
[Tools](tools.md) lists the schemas for each mode. Set `mode="discovery"` in `Settings` only
for trusted operators who may read data within the scope of the server's API key.
To see which tools a particular server exposes, use MCP `tools/list`.

::: permit_mcp.create_server

::: permit_mcp.PermitTools

::: permit_mcp.Settings

::: permit_mcp.ConfigError

::: permit_mcp.IdentityResolver
    options:
      members: [__call__]

::: permit_mcp.bound_user

::: permit_mcp.access_token_subject

::: permit_mcp.IdentityError

::: permit_mcp.TOOL_NAMES
    options:
      show_attribute_values: false
