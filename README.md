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
| `apply_delete` | Applies a plan that deletes or takes away, such as a user's role |
| `apply_admin_change` | Applies a plan that administers Permit, such as one that gives a member access to a project |

The last five are there when the server can [change something](#changing-something): over stdio
always, over HTTP only with `PERMIT_MCP_PLAN_KEYS`. Without it, no tool changes anything.

`read` lists 30 items at a time unless it is asked for more, and up to 100, or 1000 where the Permit
API allows it. A result has at most 64 KiB of data. The result says when something is left out, and
how to get the rest. When the Permit API cannot be reached, or answers with 429 or a server error,
`read` tries up to three times.

When 10 requests in a row to the Permit API, the PDP or the token endpoint fail, because there is no
connection, no answer in time or one with a status from 502 up, the server sends that service
nothing for 5 seconds. Calls that need it fail at once. Then one request goes through, to see
whether the service is back. A 500 does not count, as it can be about that one request.

## Running the server

`permit-mcp stdio` serves the one client that starts it, and acts with a Permit API key.
`permit-mcp http` serves callers who sign in at an identity provider, and acts as each of them. It
answers `/livez` and `/readyz` for probes, and expects a proxy in front of it that ends TLS. After
SIGTERM it finishes the calls in flight and sends the last traces, which can take 131 seconds: let
a container run that long.
For Permit on-prem, [set up Keycloak](deploy/keycloak/README.md) first.

The settings are environment variables. Each is required, unless it has a default or is optional.

| Variable | Command | Meaning |
| --- | --- | --- |
| `PERMIT_API_URL` | both | The Permit API. The default is `https://api.permit.io` |
| `PERMIT_PDP_URL` | both | The policy decision point (PDP) that answers [decisions](#decisions). The questions go there with the API key of the environment that they are about. The default is the cloud PDP of Permit, `https://cloud-pdp.api.permit.io`, which evaluates no ABAC rules and no custom Rego |
| `PERMIT_API_KEY` | `stdio` | The Permit API key. `http` refuses to start when it is set |
| `PERMIT_API_AUDIENCE` | `http` | The audience of access tokens for the Permit API |
| `PERMIT_MCP_URL` | `http` | The URL that clients use, such as `https://mcp.example.com/mcp`. It is also the audience of the access tokens that the server accepts |
| `PERMIT_MCP_LISTEN` | `http` | The address to listen on. The default is `127.0.0.1:8080` |
| `PERMIT_MCP_ALLOWED_HOSTS` | `http` | Optional: further values of the `Host` header to accept, separated by commas |
| `PERMIT_MCP_ISSUER` | `http` | The issuer of the access tokens, exactly as in their `iss` claim |
| `PERMIT_MCP_JWKS_URL` | `http` | Where the issuer publishes its signing keys |
| `PERMIT_MCP_ALGORITHMS` | `http` | The signing algorithms to accept, such as `RS256`, separated by commas |
| `PERMIT_MCP_TOKEN_URL` | `http` | The token endpoint of the issuer, where the server exchanges a caller's token for one for the Permit API |
| `PERMIT_MCP_CLIENT_ID` | `http` | The client that the server is at the issuer |
| `PERMIT_MCP_CLIENT_SECRET` | `http` | The secret of that client |
| `PERMIT_MCP_VALKEY_URL` | `http` | Optional: the [Valkey](https://valkey.io) that the replicas share, such as `valkeys://valkey.example.com:6379`. It holds the counts of their [limits](#logs-and-limits) and, with `PERMIT_MCP_PLAN_KEYS`, which needs it, the [ids of used plans](#valkey-and-plans). The URL can hold a user and a password, and the number of a database as its path. `valkey` is the scheme without TLS, and `rediss` and `redis` mean the same as the two. It has to be one server, not a cluster |
| `PERMIT_MCP_GATEWAY_JWKS_URL` | `http` | Optional: where a [Permit MCP Gateway](#through-the-permit-mcp-gateway) publishes its signing keys, such as `https://example.agent.security/.well-known/gateway-jwks.json`. With it, the [record](#logs-and-limits) of a call says which gateway it came through. Without it, the token of a gateway is dropped and nothing is recorded of it |
| `PERMIT_MCP_PLAN_KEYS` | `http` | Optional: turns on [changes](#changing-something). One or two keys that plans are signed with, of at least 32 characters each, separated by a comma, the current one first. Every replica needs the same ones. They are secrets: make them at random, such as with `openssl rand -base64 32`. `stdio` needs no setting for changes: it can always make them, as far as its API key may |
| `PERMIT_MCP_ALLOW_PLAIN_HTTP` | both | `true` accepts `http` and `valkey` URLs to other machines, for a network that you trust. The default is `false` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | both | Optional: the OpenTelemetry collector to send traces to, over OTLP/HTTP. The other [`OTEL_EXPORTER_OTLP_*` variables](https://opentelemetry.io/docs/specs/otel/protocol/exporter/) apply too. With `OTEL_EXPORTER_OTLP_HEADERS`, which can hold a key, the URL must use https like the others. Without a collector no trace leaves the server |

With `PERMIT_MCP_VALKEY_URL`, a server that you run outside the [container image](#container-image)
also needs `VALKEY_NO_PROTOCOL_BUG_PANIC=true` in its environment, as the image sets it: without it,
a reply from Valkey that nobody asked for ends the whole process.

## Scopes

Over HTTP, an access token grants scopes. The server accepts no token without `permit:read`, which
is all that reading and [decisions](#decisions) need. To [plan a change](#changing-something) and to
apply it, the token also needs the scope of the operation:

| Scope | Operations that | Applied with |
| --- | --- | --- |
| `permit:data:write` | change data | `apply_data_change` |
| `permit:policy:write` | change the policy | `apply_policy_change` |
| `permit:delete` | delete or take away | `apply_delete` |
| `permit:admin` | administer projects, environments, members and policy guards | `apply_admin_change` |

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

## Through the Permit MCP Gateway

The [Permit MCP Gateway](https://docs.permit.io/permit-mcp-gateway/overview) can stand between the
clients and a server that runs `permit-mcp http`. It signs each person in at the issuer of the
server and sends their access token along, so a call through it can do what that person can, and no
more.

- Reading and [decisions](#decisions) work. Changes need their [scopes](#scopes), and the gateway has
  to ask for those when a person signs in. Today it asks for `permit:read` only.
- The gateway also sends a token of its own, in `X-Gateway-Auth`. With `PERMIT_MCP_GATEWAY_JWKS_URL`
  the server checks it and records what it says. It never lets a request in, and a call goes on
  without it, with one that is not valid, and while the keys of the gateway cannot be fetched.

## Decisions

`check`, `check_bulk`, `who_can` and `what_can` ask the PDP with the API key of the environment,
which the server gets from the Permit API as the caller. Permit gives that key only to a member with
write access to the environment, and in some older environments only to one with admin access.
Reading is not enough. A server whose own API key is one of that very environment uses it, and gets
none.

A key that the server got is kept in memory for 5 minutes, so a member who loses the access can go
on asking for up to that long.

The cloud PDP [limits the requests](https://docs.permit.io/concepts/pdp/cloud-pdp-capabilities/) from
one IP address in a minute. All callers of one server share those limits.

## Changing something

A change takes two calls: a plan, which shows what would change, and an apply, which does it.

1. `plan_change` takes an operation, an organization and the arguments, and sends nothing but reads.
   It shows the differences, what goes along with them, such as the assignments of a role that is
   deleted, what else the operation changes, and which fields are replaced without Permit showing
   what they have now. For a change of projects, environments, members or policy guards, `warnings`
   says what a person has to know before they confirm it. The result has a `plan_id`, and
   `apply_with` names the tool that applies it. There is no plan id when nothing would change, or
   when not every change could be shown, unless the operation deletes.
2. That tool takes the `plan_id` with the same `operation`, `organization_id` and `arguments`. The
   server keeps no plan: the id is signed, and is valid once, for five minutes, for this caller,
   these arguments and the state that was read. The tool reads the state again and refuses when it
   is no longer that of the plan. Then it sends the write once, never again, and shows what a read
   says afterwards.

Before a change of the policy, a delete, a change of projects, environments, members or policy
guards, or a change of data that gives or takes access, the server asks the person at the client to
confirm, through MCP elicitation. It writes the question itself, from the plan: what to know first,
the operation, where it applies, the differences and what goes along with them, what is lost first.
Without a yes nothing is written, and the plan is not used up. The person has as long as the plan is
valid. `confirmation` in the result of `plan_change` says beforehand what will happen:

| The client | Policy, and data that gives or takes access | Deletes, and what `apply_admin_change` does |
| --- | --- | --- |
| can show a form of the server | after the person confirmed | after the person confirmed |
| cannot | without a question of the server: the model is told to show the plan and get a yes | refused, and the plan has no id |

A client cannot when it does not say that it supports elicitation with forms, or when it uses the
version 2025-11-25 of the protocol over HTTP, where the server has no way to ask it. The server
cannot tell whether a client really showed the question to a person.

After any other error of an apply tool, plan again: the new plan starts from what is there now. Do
not repeat the call. When the error says that nobody knows whether Permit carried the write out,
look at what is there before you do anything else.

`plan_change` refuses arguments that would decide whose tokens sign users in to Elements (`jwks`),
name the person who invites a member, or copy into an environment that is there. It takes the address
of a new member only as in `name@example.com`, and a member who is there by id.

`describe_operation` names `plan_change` in `run_with` for every operation that writes. A Permit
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
confirmation and trace id, and nothing of its input or result. The outcome is `ok`, `unknown_tool`,
`invalid_input`, `missing_scope`, `limited`, `refused`, `unavailable`, `canceled`, `failed` or
`unknown`, for a write of which nobody knows whether Permit carried it out. The operation in the
record of `read`, `describe_operation`, `plan_change` and the apply tools is the one that the call
names, once it is known to exist.

Three more outcomes are about the question to a person: `asked` for a call that ended with the
question, `declined` when they said no, and `dismissed` when they closed it or gave no answer that
counts. The answer comes with a call and a record of its own, but over stdio with the version
2025-11-25 of the protocol the question, the answer and the write are one call. The confirmation is
`person` when they confirmed the change, `asked` when the server asked and no yes came that counts,
`cannot_ask` when they should have confirmed it and the client cannot ask them, and empty for all
other calls.

With `PERMIT_MCP_GATEWAY_JWKS_URL`, the record of a call that came with a gateway's token also has
the field `gateway`. It is `valid`, `invalid`, or `unchecked` when the server did not have the keys
of the gateway, because they could not be fetched or were still on their way. Only for a valid token
are there `gateway_host`, `gateway_person` and `gateway_token_id`: the host of the gateway, the
person who signed in there, and the id of the token.

Each caller can make 120 calls of tools in a minute, 30 of them at once, and all members of an
organization together 600, 100 of them at once. A call may take 80 seconds, and one that waits for
the answer of a person over stdio as long as the plan is valid.

Every replica counts these calls for itself, unless `PERMIT_MCP_VALKEY_URL` is set. Then all replicas
count them together: 30 calls of a caller in each 15 seconds, and 100 of an organization in each 10.
When the Valkey cannot be reached, a replica logs a warning, counts for itself for 10 seconds and
then asks the Valkey again, so the server starts and reads without it. The Valkey gets the counts
under hashes of the caller and the organization, and nothing else of them.

Over HTTP there is a limit on all requests of a caller too, whatever they ask for: 600 in a minute,
in bursts of up to 200, and no more than 20 that are being served. The server answers
`429 Too Many Requests` to the others before it reads them, and logs `too many requests` with the
member and the client at most once a minute. A request body can have 64 KiB. Every replica counts
these for itself.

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
[above](#running-the-server) in a file, `permit-mcp.env`, of `NAME=value` lines:

```sh
docker run --rm permit-mcp version
docker run --rm --read-only --cap-drop=ALL --stop-timeout 135 \
  --publish 127.0.0.1:8080:8080 --env-file permit-mcp.env permit-mcp
```

For one local client over stdio, with the API key of your environment:

```sh
docker run --rm -i --env PERMIT_API_KEY permit-mcp stdio
```

## Verifying a release

There is no release of 2.0 yet. Each release on the
[releases page](https://github.com/permitio/permit-mcp/releases) will hold:

- `permit-mcp_<version>_<os>_<arch>.tar.gz` for Linux and macOS (`darwin`), and `.zip` for Windows,
  each for `amd64` and `arm64`. `<version>` has no `v`.
- `sbom.cdx.json`, the software bill of materials of the binaries, in CycloneDX.
- `checksums.txt`, the SHA-256 of the six archives and of the SBOM.
- `checksums.txt.sigstore.json`, the signature of `checksums.txt`.

To check a release you need [cosign](https://github.com/sigstore/cosign) 3 and the
[GitHub CLI](https://cli.github.com), signed in. Set the tag and your archive, and download:

```sh
tag=v2.0.0
file=permit-mcp_${tag#v}_linux_amd64.tar.gz
base=https://github.com/permitio/permit-mcp/releases/download/$tag
for name in "$file" checksums.txt checksums.txt.sigstore.json; do
  curl --fail --location --proto '=https' --output "$name" "$base/$name"
done
```

Check the checksum (on macOS, `shasum -a 256` in place of `sha256sum`), then that the release
workflow of this repository signed the checksums at this tag:

```sh
grep "  $file\$" checksums.txt | sha256sum --check
identity=https://github.com/permitio/permit-mcp/.github/workflows/ci.yml@refs/tags/$tag
cosign verify-blob --bundle checksums.txt.sigstore.json --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
```

Check the build provenance, which says which workflow run built the file:

```sh
gh attestation verify "$file" --repo permitio/permit-mcp --cert-identity "$identity" \
  --source-ref "refs/tags/$tag" --deny-self-hosted-runners
```

The image of a release is signed in the same way. Its repository does not exist yet, so
`<image-repository>` below stands for it:

```sh
cosign verify --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "<image-repository>:$tag"
```

The output names the digest that was verified. Run the image by that digest,
`<image-repository>@sha256:...`, as a tag can be moved.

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
| `internal/permitapi` | The only package that sends requests to the Permit API and the PDP. A session checks the member and the organization first |
| `internal/credentials` | The credential for a call to the Permit API: an API key, or a token that the identity provider gives in exchange for the caller's |
| `internal/credentials/httpcall` | Sends a request with a span of its own, bounds its answer, keeps the answer out of errors, and stops sending to a service that is down |
| `internal/oauth` | Verifies the access token of a request, gives the tools the signed-in caller and its scopes, and writes the challenge for a missing scope |
| `internal/logging` | The loggers of the commands, which redact credentials, and `Secret`, the type that keeps one out of logs |
| `internal/tracing` | Starts the OpenTelemetry traces and sends them to a collector when there is one |
| `deploy/keycloak` | A Keycloak realm for Permit on-prem or local, and [how to set it up](deploy/keycloak/README.md) |
| `tools` | A Go module of its own for the checks: the commands in `cmd`, the tests of the CI scripts in `ci`, and the pinned versions of tools |
| `tools/conformance` | The pinned MCP conformance suite and the checks of it that may fail |
| `.github/scripts` | What the workflows run |

## Security

[SECURITY.md](SECURITY.md) says how to report a vulnerability.

## License

[MIT](LICENSE)
