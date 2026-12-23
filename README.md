# Permit MCP

> [!IMPORTANT]
> **2.0 is a work in progress and has nothing to use yet.** The current version is 1.x: its code,
> documentation and examples are on the
> [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1).

Version 2.0 will be a [Model Context Protocol](https://modelcontextprotocol.io) server for
[Permit.io](https://permit.io), written from scratch in Go. So far this branch holds the module, its
checks, the first parts of the server, which has no tool and no transport yet, and a `permit-mcp`
command that prints its version.

## Development

You need Go 1.27 or newer, `jq`, `curl` and a Unix shell. On Linux, the race detector
also needs a C compiler.

```sh
go run ./cmd/permit-mcp version

.github/scripts/fetch-tool.sh gitleaks  # once: the tests of the CI scripts run it
.github/scripts/test.sh                 # every test, with the race detector and the coverage gate
```

[CONTRIBUTING.md](CONTRIBUTING.md) has the Git hooks and the command of every other check.

## Layout

| Path | Contents |
| --- | --- |
| `cmd/permit-mcp` | The command |
| `internal/server` | Builds the MCP server and serves it over stateless HTTP and over stdio |
| `internal/tools` | Registers the tools of the server; there is none yet |
| `internal/permitapi` | The only package that sends requests to the Permit API and the PDP. A session checks the member and the organization first |
| `internal/credentials` | The credential for a call to the Permit API: an API key, or a token that the identity provider gives in exchange for the caller's |
| `internal/credentials/httpcall` | Sends a request, bounds its answer and keeps the answer out of errors |
| `internal/oauth` | Verifies the access token of a request, and gives the tools the signed-in caller and its scopes |
| `internal/logging` | `Secret`, the type that keeps a credential out of logs |
| `tools` | A Go module of its own for the checks: `cmd/checkgotest`, the tests of the CI scripts in `ci`, and the pinned versions of tools |
| `.github/scripts` | What the workflows run |
| `package.json` | The tools that check the TypeScript in `.github/scripts` |

## Security

[SECURITY.md](SECURITY.md) says how to report a vulnerability.

## License

[MIT](LICENSE)
