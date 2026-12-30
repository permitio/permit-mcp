# Permit MCP

> [!IMPORTANT]
> **2.0 is a work in progress, and it has few tools so far.** The current version is 1.x: its
> code, documentation and examples are on the
> [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1).

Version 2.0 will be a [Model Context Protocol](https://modelcontextprotocol.io) server for
[Permit.io](https://permit.io), written from scratch in Go. So far the `permit-mcp` command serves
MCP over HTTP and over stdio, with these tools:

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
| `plan_change` | Shows what a write would change, without doing it |
| `apply_data_change` | Applies a plan that changes data, such as one that creates a user or assigns a role |
| `apply_policy_change` | Applies a plan that changes the policy, such as one that creates a role |
| `apply_delete` | Applies a plan of an operation that can delete or take away, such as a user's role |

The last four are there when the server can [change something](#changing-something): over stdio
always, over HTTP only with `PERMIT_MCP_PLAN_KEYS`. Without it, no tool changes anything.

`read` lists 30 items at a time unless it is asked for more, and up to 100, or 1000 where the Permit
API allows it. A result has at most 64 KiB of data. It says when something is left out, and for a
list how to get the rest. One object of more than 64 KiB is not shown. When the Permit API cannot be
reached, or answers with 429 or a server error, the tools ask it up to three times. A write is sent
once.

When 10 requests in a row to the Permit API, the PDP or the token endpoint fail, because there is no
connection, no answer in time or one with a status from 502 up, the server sends that service
nothing for 5 seconds. Calls that need it fail at once. Then one request goes through, to see
whether the service is back. A 500 does not count, as it can be about that one request.

## Running the server

`permit-mcp stdio` serves the one client that starts it, and acts with a Permit API key. When the
client closes stdin, the calls in flight have 10 seconds to end. SIGINT and SIGTERM cancel them at
once. A call that has begun to [change something](#changing-something) is not canceled, and can take
22 seconds more. Do not kill the process before that, as nothing would say how the change ended.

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
| `PERMIT_MCP_VALKEY_URL` | `http` | Optional: the [Valkey](https://valkey.io) that the replicas share, such as `valkeys://valkey.example.com:6379`. It holds the counts of their [limits](#logs-and-limits) and, with `PERMIT_MCP_PLAN_KEYS`, which needs it, the [ids of used plans](#valkey-and-plans). The URL can hold a user and a password, and the number of a database as its path. `valkey` is the scheme without TLS, and `rediss` and `redis` mean the same as the two. It has to be one server, not a cluster |
| `PERMIT_MCP_PLAN_KEYS` | `http` | Optional: turns on [changes](#changing-something). One or two keys that plans are signed with, of at least 32 characters each, separated by a comma, the current one first. Every replica needs the same ones. They are secrets: make them at random, such as with `openssl rand -base64 32`. `stdio` needs no setting for changes: it can always make them, as far as its API key may |
| `PERMIT_MCP_ALLOW_PLAIN_HTTP` | both | `true` accepts `http` and `valkey` URLs to other machines, for a network that you trust. The default is `false` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | both | Optional: the OpenTelemetry collector to send traces to, over OTLP/HTTP. The other [`OTEL_EXPORTER_OTLP_*` variables](https://opentelemetry.io/docs/specs/otel/protocol/exporter/), `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` apply too. The URL must use https like the others when `OTEL_EXPORTER_OTLP_HEADERS` is set or a segment of its path has 16 characters or more, as either can hold a key. The log shows `[redacted]` in place of the value of a header with `key`, `token`, `secret` or `auth` in its name, if it has 8 characters or more, and in place of any other value, or segment of the path of the URL, of 16 characters or more. Without a collector no trace leaves the server |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | both | Optional: the proxy for the requests that the server sends to `https` and to `http` URLs, and the hosts that it reaches without one |

## Scopes

Over HTTP, an access token grants scopes. The server accepts no token without `permit:read`, which
is all that reading and [decisions](#decisions) need. To [plan a change](#changing-something) and to
apply it, the token also needs the scope of the operation:

| Scope | Operations that | Applied with |
| --- | --- | --- |
| `permit:data:write` | change data | `apply_data_change` |
| `permit:policy:write` | change the policy | `apply_policy_change` |
| `permit:delete` | can delete or take away | `apply_delete` |

An update of a role, an action, an action group, a resource type, a resource instance, a tenant or a
user needs `permit:delete`, whatever it changes, because the permissions, actions or attributes that
it sends replace all that are there. So does `approve_user_invite`, which can replace the attributes
of a user who exists already, and `update_implicit_grants_conditions`, which can take a derived role
away. `assign_permissions_to_role` and `assign_permissions_to_resource_role` only add some, so
`permit:policy:write` is enough for them.

`update_condition_set` needs only `permit:policy:write`, although new conditions can end access.
`assign_role`, `assign_role_to_user` and `bulk_assign_role` need only `permit:data:write`, because
they are there to give roles, although a role on a resource instance can end a derived role there
that is set not to apply next to a direct one.

`tools/list` shows a caller only the tools whose scope the token grants, so each apply tool appears
once the token has its scope. `plan_change` is listed with `permit:read`, and a call of it asks for
the scope of its operation.

A request whose token lacks a scope that it needs is not served. The answer is `403 Forbidden` with a
challenge, which names every scope that the request needs, the ones that the token grants already, and
where a client finds out how to sign in:

```http
WWW-Authenticate: Bearer error="insufficient_scope", resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/mcp", scope="permit:read"
```

A client that supports this asks its user to allow those scopes, and sends the request again with the
new token. With one that does not, the user has to sign in again and allow them.

Scopes only narrow what a caller can do: the permissions of the member at Permit still apply. An API
key has no scopes, so `permit-mcp stdio` lists every tool, and the Permit API decides what the key
may do.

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

## Changing something

A change takes two calls: a plan, which shows what would change, and an apply, which does it.

1. `plan_change` takes an operation, an organization and the arguments, and sends nothing but reads.
   It shows the differences, what goes along with them, such as the assignments of a role that is
   deleted, what else the operation changes, and which fields are replaced without Permit showing
   what they have now. It does not show what Permit fills in where the arguments leave a field out,
   such as an id, a time or a default: only the result of the apply does. Its result has a
   `plan_id`, and `apply_with` names the tool that applies it. There is no plan id when nothing
   would change, or when not every change could be shown, unless the operation deletes. A plan to
   delete one object lists what goes along with it. One to delete many says only in general what can
   go along with each.
2. That tool takes the `plan_id` with the same `operation`, `organization_id` and `arguments`. The
   server keeps no plan: the id is signed, and is valid once, for five minutes, for this caller,
   these arguments and the state that was read. The tool reads the state again and refuses when it
   is no longer that of the plan. Then it sends the write once, never again, and shows what a read
   says afterwards. It looks up the ids of the project and the environment and sends the write to
   those, because another organization of the member can have the same keys.

Before a change of the policy, whatever needs `permit:delete`, or a change of data that gives or
takes access, the server asks the person at the client to confirm, through MCP elicitation. It
writes the question itself, from the plan: the operation, where it applies, the differences and what
goes along with them, what is lost first. Without a yes nothing is written, and the plan is not used
up. The person has as long as the plan is valid. `confirmation` in the result of `plan_change` says
beforehand what will happen:

| The client | What needs `permit:delete` | Other changes of the policy, and of data that gives or takes access |
| --- | --- | --- |
| can show a form of the server | after the person confirmed | after the person confirmed |
| cannot | refused, and the plan has no id | without a question of the server: the model is told to show the plan and get a yes |

A client cannot when it does not say that it supports elicitation with forms, or when it uses the
version 2025-11-25 of the protocol over HTTP, where the server has no way to ask it. The server
cannot tell whether a client really showed the question to a person.

After any other error of an apply tool, plan again: the new plan starts from what is there now. Do
not repeat the call. When the error says that nobody knows whether Permit carried the write out,
look at what is there before you do anything else.

Changes of projects, environments, organization members and policy guards cannot be planned yet:
`describe_operation` names `plan_change` in `run_with` for every operation that can. A Permit
superuser can neither plan nor apply a change.

- A decision can use the old policy or data for a while, because a change reaches the PDP later.
- The Permit API has no conditional writes. So a change that someone else makes between the second
  read and the write is not noticed, and can be overwritten.
- A change that creates something does not notice when a key in its arguments names another object by
  now, such as a role that was deleted and created again since the plan.
- An operation on many objects takes up to 50 of them in a call, so that there is time for all of
  them when Permit is slow. The result says of each what Permit shows now, and lists those that are
  not as planned in `items_not_confirmed`.

Over stdio, each process signs plans with a key of its own, so after a restart, plan again.

### Valkey and plans

The Valkey keeps the id of each plan that was used, so that no replica applies it again.

- Set its `maxmemory-policy` to `noeviction`, so that it forgets no id to free memory.
- It can still lose ids when it restarts or fails over. A plan can then be applied a second time,
  but only within its five minutes, and only while the state is still that of the plan.
- While it cannot be reached, nothing is changed. Reading goes on.

### Rotating a plan key

A replica signs plans with the first key of `PERMIT_MCP_PLAN_KEYS`, and accepts plans that either
key signed. To replace the key `old` with `new` without refusing a plan, restart all replicas three
times, each time with the next of these values:

1. `old,new`
2. `new,old`
3. `new`, once five minutes have passed since the last replica restarted with `new,old`

## Logs and limits

The server logs to stderr: `http` in JSON, and `stdio` as text. Each call of a tool has one record,
`tool call`, with the time, organization, member, client, tool, operation, target ids, tier, outcome,
confirmation and trace id, and nothing of its input or result. When a call names things by their
keys, the record has no ids of them, except that of an apply tool: it has those of the project, the
environment and the objects that the change finds there. The outcome is `ok`, `unknown_tool`,
`invalid_input`, `missing_scope`, `limited`, `refused`, `unavailable`, `canceled`, `failed` or
`unknown`, for a write of which nobody knows whether Permit carried it out, or that Permit carried
out in another organization of the member. The operation in the record of `read`,
`describe_operation`, `plan_change` and the apply tools is the one that the call names, once it is
known to exist. A call with `missing_scope` ends before that, and its record has the operation of
the tool, such as `catalog.plan`.

Three more outcomes are about the question to a person: `asked` for a call that ended with the
question, `declined` when they said no, and `dismissed` when they closed it or gave no answer that
counts. The answer comes with a call and a record of its own, but over stdio with the version
2025-11-25 of the protocol the question, the answer and the write are one call. The confirmation is
`person` when they confirmed the change, `asked` when the server asked and no yes came that counts,
`cannot_ask` when they should have confirmed it and the client cannot ask them, and empty for all
other calls.

A client of `stdio` does not have to read stderr: its calls go on without that. Up to 1024 lines
wait to be read, and the log says how many are missing after them. When the server ends, it waits
up to one second for the rest to be read. `http` drops no line: when nothing reads its stderr, its
calls wait.

Each caller can make 30 calls of tools at once and then 120 a minute, and all members of an
organization together 100 at once and then 600 a minute. A call may take 50 seconds, as many
clients and proxies wait no longer than a minute. One that waits for the answer of a person over
stdio may take as long as the plan is valid.

Every replica counts these calls for itself, unless `PERMIT_MCP_VALKEY_URL` is set. Then all replicas
count them together: 30 calls of a caller in each 15 seconds, and 100 of an organization in each 10.
When the Valkey cannot be reached, a replica logs a warning, counts for itself for 10 seconds and
then asks the Valkey again, so the server starts and reads without it. The Valkey gets the counts
under hashes of the caller and the organization, and nothing else of them.

Over HTTP there is a limit on all requests of a caller too, whatever they ask for: 200 right after
one another and then 600 a minute, and no more than 20 that are being served. The server answers
`429 Too Many Requests` to the others before it reads them. Every replica counts these for itself.
The headers of a request can have 64 KiB, and its body as well. In a body, no more than 32 objects
and lists can be inside one another.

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
| `internal/tools` | The tools. `add` registers each one, checks the scope and the limits of its calls, and maps its errors. A caller sees only the tools whose scope they granted |
| `internal/catalog` | The operations of the Permit API: what each takes and answers, generated from the pinned specification, and what the tools may do with it |
| `internal/change` | Works out what a write changes: the state after it, and the difference |
| `internal/plan` | Signs the ids of planned changes, and checks them |
| `internal/audit` | The audit record and the trace of each call of a tool |
| `internal/limits` | Bounds how many calls a caller or an organization can make, in one replica or in all together |
| `internal/valkey` | Keeps in Valkey what the replicas share: the counts of the limits, and the ids of used plans. A server that runs alone keeps those ids in memory |
| `internal/permitapi` | The only package that sends requests to Permit. A session checks the member and the organization first |
| `internal/credentials` | The credential for a call to the Permit API: an API key, or a token that the identity provider gives in exchange for the caller's |
| `internal/credentials/httpcall` | Sends a request, bounds its answer, keeps the answer out of errors, and stops sending to a service that is down. In the trace of a call of a tool the request has a span |
| `internal/oauth` | Verifies the access token of a request, gives the tools the signed-in caller and its scopes, and writes the challenge for a missing scope |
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
