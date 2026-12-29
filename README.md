# Permit MCP

> [!IMPORTANT]
> **2.0 is a work in progress, and it has few tools so far.** The current version is 1.x: its
> code, documentation and examples are on the
> [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1).

Version 2.0 will be a [Model Context Protocol](https://modelcontextprotocol.io) server for
[Permit.io](https://permit.io), written from scratch in Go. So far the `permit-mcp` command serves
MCP over HTTP and over stdio, with these tools, none of which changes data or policies:

| Tool | What it does |
| --- | --- |
| `whoami` | Shows who the server acts as, and the organizations, projects and environments within reach |
| `search_operations` | Finds operations of the Permit API by a few words |
| `describe_operation` | Shows what an operation takes, which fields it answers with, its tier, its scope and its side effects |
| `read` | Runs an operation that reads, and answers with those fields only |
| `check` | Whether a user may do an action on a resource |
| `check_bulk` | The same for up to 100 questions at once |
| `who_can` | Which users may do an action |
| `what_can` | What a user may do |

`read` lists 30 items at a time unless it is asked for more, and up to 100, or 1000 where the Permit
API allows it. A result has at most 64 KiB of data. It says when something is left out, and for a
list how to get the rest. One object of more than 64 KiB is not shown. When the Permit API cannot be
reached, or answers with 429 or a server error, the tools ask it up to three times.

## Running the server

`permit-mcp stdio` serves the one client that starts it, and acts with a Permit API key. When the
client closes stdin, the calls in flight have 10 seconds to end. SIGINT and SIGTERM cancel them at
once.

`permit-mcp http` serves callers who sign in at an identity provider, and acts as each of them. It
answers `/livez` and `/readyz` for probes, and expects a proxy in front of it that ends TLS. It does
not serve web pages: a request to the MCP endpoint with an `Origin` header, which a browser adds,
gets `403 Forbidden`. After SIGTERM it finishes the calls in flight and sends the last traces, which
can take 131 seconds: let a container run that long.

The settings are environment variables. Each is required, unless it has a default or is optional.

| Variable | Command | Meaning |
| --- | --- | --- |
| `PERMIT_API_URL` | both | The Permit API. The default is `https://api.permit.io` |
| `PERMIT_PDP_URL` | both | The policy decision point (PDP) that answers [decisions](#decisions). The questions go there with the API key of the environment that they are about. The default is the cloud PDP of Permit, `https://cloudpdp.api.permit.io`, which evaluates no ABAC rules and no custom Rego. It has no default when `PERMIT_API_URL` is not the default, as those keys would go to Permit's cloud |
| `PERMIT_API_KEY` | `stdio` | The Permit API key. `http` refuses to start when it is set |
| `PERMIT_API_AUDIENCE` | `http` | The audience of access tokens for the Permit API |
| `PERMIT_MCP_URL` | `http` | The URL that clients use, such as `https://mcp.example.com/mcp`. It must have a path and be written as clients send it: the host in lower case, one beyond ASCII like `xn--tda.example.com`, an IP address like `192.0.2.1` or `[2001:db8::1]`, no default port, no zero before a port, and no empty part, `.`, `..` or character that a URL escapes in the path. It is also the audience of the access tokens that the server accepts |
| `PERMIT_MCP_LISTEN` | `http` | The address to listen on. The default is `127.0.0.1:8080` |
| `PERMIT_MCP_ALLOWED_HOSTS` | `http` | Optional: further values of the `Host` header to accept, separated by commas |
| `PERMIT_MCP_ISSUER` | `http` | The issuer of the access tokens, exactly as in their `iss` claim |
| `PERMIT_MCP_JWKS_URL` | `http` | Where the issuer publishes its signing keys |
| `PERMIT_MCP_ALGORITHMS` | `http` | The signing algorithms to accept, such as `RS256`, separated by commas |
| `PERMIT_MCP_TOKEN_URL` | `http` | The token endpoint of the issuer, where the server exchanges a caller's token for one for the Permit API |
| `PERMIT_MCP_CLIENT_ID` | `http` | The client that the server is at the issuer |
| `PERMIT_MCP_CLIENT_SECRET` | `http` | The secret of that client |
| `PERMIT_MCP_ALLOW_PLAIN_HTTP` | both | `true` accepts `http` URLs to other machines, for a network that you trust. The default is `false` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | both | Optional: the OpenTelemetry collector to send traces to, over OTLP/HTTP. The other [`OTEL_EXPORTER_OTLP_*` variables](https://opentelemetry.io/docs/specs/otel/protocol/exporter/), `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` apply too. The URL must use https like the others when `OTEL_EXPORTER_OTLP_HEADERS` is set or a segment of its path has 16 characters or more, as either can hold a key. The log shows `[redacted]` in place of the value of a header with `key`, `token`, `secret` or `auth` in its name, if it has 8 characters or more, and in place of any other value, or segment of the path of the URL, of 16 characters or more. Without a collector no trace leaves the server |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | both | Optional: the proxy for the requests that the server sends to `https` and to `http` URLs, and the hosts that it reaches without one |

## Decisions

`check`, `check_bulk`, `who_can` and `what_can` ask the PDP with the API key of the environment,
which the server gets from the Permit API as the caller. Permit gives that key only to a member with
write access to the environment, and in some older environments only to one with admin access.
Reading is not enough. A server whose own API key is one of that very environment uses it, and gets
none.

A key that the server got is used for up to 5 minutes, so a member who loses the access can go on
asking for that long.

A PDP that you run yourself accepts only the key that it was started with, so it answers for one
environment. For `http`, start it with the key that the Permit API gives for that environment at
`GET /v2/api-key/{project}/{environment}`. A Nexus PDP has an API key of its own, and does not accept
the one of the environment. So it does not work with `http`, and with `stdio` only when
`PERMIT_API_KEY` is the key of that PDP.

The tools send no attributes and no context. A PDP that evaluates ABAC rules uses the attributes
that Permit has, so an application that sends its own can get another answer.

Permit shows the decisions in its audit log, and counts the users that they are about as
[monthly active users](https://docs.permit.io/manage-your-account/workspace-usage/), which plans
limit.

The cloud PDP [limits the requests](https://docs.permit.io/concepts/pdp/cloud-pdp-capabilities/) from
one IP address in a minute. All callers of one server share those limits.

## Logs and limits

The server logs to stderr: `http` in JSON, and `stdio` as text. Each call of a tool has one record,
`tool call`, with the time, organization, member, client, tool, operation, target ids, tier, outcome
and trace id, and nothing of its input or result. The outcome is `ok`, `unknown_tool`,
`invalid_input`, `missing_scope`, `limited`, `refused`, `unavailable`, `canceled` or `failed`. The
operation in the record of `read` and `describe_operation` is the one that the call names, once it is
known to exist.

A client of `stdio` does not have to read stderr: its calls go on without that. Up to 1024 lines
wait to be read, and the log says how many are missing after them. When the server ends, it waits
up to one second for the rest to be read. `http` drops no line: when nothing reads its stderr, its
calls wait.

Each caller can make 30 calls of tools at once and then 120 a minute, and all members of an
organization together 100 at once and then 600 a minute. A call may take 50 seconds, as many
clients and proxies wait no longer than a minute.

Over HTTP there is a limit on all requests of a caller too, whatever they ask for: 200 right after
one another and then 600 a minute, and no more than 20 that are being served. The server answers
`429 Too Many Requests` to the others before it reads them. Every replica counts for itself. The
headers of a request can have 64 KiB, and its body as well. In a body, no more than 32 objects and
lists can be inside one another.

A call over HTTP that is refused for a header, such as one that names another tool, has a
`tool call` record too, with the outcome `invalid_input` and no tool. A request that is refused
before the server has decoded its body, or that calls no tool, has none. For most of them, the log
has one of these:

- `refused an access token`, with the reason, when the token is not valid or does not grant
  `permit:read`, when the signing keys of its issuer cannot be fetched, and when a request has more
  than one `Authorization` header: 60 times for each reason and then once a second at most.
- `refused a request`, with the reason and the `Host`, when that is not the one of `PERMIT_MCP_URL`
  or in `PERMIT_MCP_ALLOWED_HOSTS`, and with the reason alone when the request has an `Origin`: at
  most once a minute for each of the two.
- `refused a request`, with the reason, the member and the client, when there are too many requests,
  when the body is too long, does not arrive in full, is nested too deeply or is not one JSON-RPC
  message, and when the protocol version is not served or a header does not match the body: at most
  once a minute for each reason and caller.

The log has nothing about a request without a bearer token, as clients send one to find out where to
sign in, or about one to a path that the server does not have. It has nothing about other refusals
of a request that calls no tool either, such as those for its HTTP method, its `Accept` or
`Content-Type` header, a missing `Mcp-Method` header, or an MCP method that the server does not
have.

## Container image

The image holds the `permit-mcp` command on a
[distroless](https://github.com/GoogleContainerTools/distroless) base: no shell, no package manager,
and a user that is not root. It runs `permit-mcp http` unless you name another command, listens on
port 8080 on all interfaces, and needs no write access to its filesystem and no Linux capability.
It is not published anywhere yet, so you build it from a checkout. This builds it for the processor
of your machine, with Go and Docker:

```sh
CGO_ENABLED=0 GOOS=linux go build -trimpath \
  -o "bin/image/linux/$(go env GOARCH)/permit-mcp" ./cmd/permit-mcp
docker build --file Dockerfile --tag permit-mcp bin/image
```

`permit-mcp version` in the image names the commit of the checkout. Run the server with the settings
[above](#running-the-server) in a file, `.env.permit-mcp`, of `NAME=value` lines:

```sh
docker run --rm permit-mcp version
docker run --rm --read-only --cap-drop=ALL --stop-timeout 135 \
  --publish 127.0.0.1:8080:8080 --env-file .env.permit-mcp permit-mcp
```

For one local client over stdio, with the API key of your environment:

```sh
docker run --rm -i --env PERMIT_API_KEY permit-mcp stdio
```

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
| `internal/config` | Reads the settings from environment variables |
| `internal/server` | Builds the MCP server and serves it over stateless HTTP and over stdio. `testdata/surface.json` records what clients see |
| `internal/tools` | The tools. `add` registers each one, checks the scope and the limits of its calls, and maps its errors |
| `internal/catalog` | The operations of the Permit API: what each takes and answers, generated from the pinned specification, and what the tools may do with it |
| `internal/audit` | The audit record and the trace of each call of a tool |
| `internal/limits` | Bounds how many calls a caller or an organization can make |
| `internal/permitapi` | The only package that sends requests to Permit. A session checks the member and the organization first |
| `internal/credentials` | The credential for a call to the Permit API: an API key, or a token that the identity provider gives in exchange for the caller's |
| `internal/credentials/httpcall` | Sends a request, bounds its answer and keeps the answer out of errors. In the trace of a call of a tool the request has a span |
| `internal/oauth` | Verifies the access token of a request, and gives the tools the signed-in caller and its scopes |
| `internal/logging` | The loggers of the commands, which redact credentials, and `Secret`, the type that keeps one out of logs |
| `internal/tracing` | Starts the OpenTelemetry traces and sends them to a collector when there is one |
| `internal/standin` | Local servers that take the place of the Permit API and the PDP, for the tests and the evaluation |
| `internal/eval` | Measures how well a model works with the tools. [CONTRIBUTING.md](CONTRIBUTING.md) says how to run it |
| `tools` | A Go module of its own for the checks: the commands in `cmd`, the tests of the CI scripts in `ci`, and the pinned versions of tools |
| `tools/conformance` | The pinned MCP conformance suite and the checks of it that may fail |
| `.github/scripts` | What the workflows run |

## Security

[SECURITY.md](SECURITY.md) says how to report a vulnerability.

## License

[MIT](LICENSE)
