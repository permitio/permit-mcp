# Running the server

This page is for whoever runs `permit-mcp http`, the server that several people sign in to. For the
server that one MCP client starts on one computer, the [README](../README.md#connect-a-client) is
enough; the parts of this page that are about `stdio` too say so.

- [What it needs](#what-it-needs)
- [Settings](#settings)
- [Scopes](#scopes)
- [MCP clients](#mcp-clients)
- [Through the Permit MCP Gateway](#through-the-permit-mcp-gateway)
- [Decisions](#decisions)
- [Turning on changes](#turning-on-changes)
- [Switches](#switches)
- [Only where MCP is turned on](#only-where-mcp-is-turned-on)
- [Limits](#limits)
- [Memory](#memory)
- [Logs and traces](#logs-and-traces)
- [Container image](#container-image)

## What it needs

`permit-mcp http` keeps no session, so any replica can answer any request. It expects a proxy in
front of it that ends TLS, and an identity provider where the members of your Permit workspace sign
in. For Permit on-prem that is Keycloak, and
[there is a realm for it with a page on how to set it up](../deploy/keycloak/README.md). Whatever the
provider is, it has to do this:

- It signs access tokens as JWTs, with one of `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`,
  `ES256`, `ES384` and `ES512`, and publishes its keys as a JWK set. An RSA key has 2048 to 8192
  bits. The header of a token names its key in `kid`, and has the `typ` `JWT` or `at+jwt`. If there
  is a claim `typ`, it is `Bearer`.
- A token for the server has the URL of the server in `aud`, and not the audience of the Permit API.
  It has `iss`, `sub` and `exp`, the client in `azp` or `client_id`, and the [scopes](#scopes) in
  `scope`, separated by spaces. A token that is bound to a key of the client (`cnf`) is refused.
- It exchanges such a token for one for the Permit API (RFC 8693), when the server asks with its
  client id and secret. The new token is a JWT too, with the same `iss` and `sub`, the audience of
  the Permit API and not the URL of the server, and the client id of the server in `azp` or
  `client_id`.
- The Permit API trusts it, and takes its tokens. Permit has to know the member already: they signed
  in to the Permit dashboard once. Members who sign in there with single sign-on (SSO) are not
  supported.

How to arrange all of this is described for Permit on-prem only. With Permit's cloud, use
`permit-mcp stdio`, unless Permit told you which issuer and audience to use.

The server serves no web pages: a request to the MCP endpoint with an `Origin` header, which a
browser adds, gets `403 Forbidden`. `/livez` and `/readyz` answer probes. After SIGTERM the server
finishes the calls in flight and sends the last traces, which can take 131 seconds: let a container
run that long.

`permit-mcp stdio` ends when its client closes stdin. The calls in flight then have 10 seconds to
end, and SIGINT and SIGTERM cancel them at once. A call that has begun to change something is not
canceled, and can take 22 seconds more. Do not kill the process before that, as nothing would say
how the change ended.

The proxy in front of the server has to do this:

- It sends the server the path of `PERMIT_MCP_URL`, such as `/mcp`, and the one at which clients find
  out where to sign in, such as `/.well-known/oauth-protected-resource/mcp`. It passes on the `Host`
  header, or `PERMIT_MCP_ALLOWED_HOSTS` names the one that it sends.
- It adds no `Authorization` header of its own. The server refuses a request that has two.
- It waits 60 seconds or longer for an answer, as a call can take 50 and the keys for its token 5.
  When it gives up on a change, nobody knows whether Permit carried it out.
- It closes a connection to the server on which nothing happens before the server does, which is
  after 620 seconds. Otherwise a request can meet the end of its connection, and is lost.
- It sends no `POST` twice. When that makes a change, the answer to the second one says that the plan
  was used before, and the client never sees what the first one did.

## Settings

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
| `PERMIT_MCP_VALKEY_URL` | `http` | Optional: the [Valkey](https://valkey.io) that the replicas share, such as `valkeys://valkey.example.com:6379`. It holds the counts of their [limits](#limits) and, with `PERMIT_MCP_PLAN_KEYS`, which needs it, the [ids of used plans](#valkey-and-plans). The URL can hold a user and a password, and the number of a database as its path. `valkey` is the scheme without TLS, and `rediss` and `redis` mean the same as the two. It has to be one server, not a cluster |
| `PERMIT_MCP_GATEWAY_JWKS_URL` | `http` | Optional: where a [Permit MCP Gateway](#through-the-permit-mcp-gateway) publishes its signing keys, on a host that exists there, such as `https://example.agent.security/.well-known/gateway-jwks.json`. With it, the [record](#logs-and-traces) of a call says which gateway it came through. Without it, the token of a gateway is dropped and nothing is recorded of it |
| `PERMIT_MCP_ALLOWED_CLIENTS` | `http` | Optional: the only apps whose access tokens the server accepts, such as [the one of a gateway](#only-through-the-gateway), as their client ids at the issuer, separated by commas. Without it the server accepts the tokens of every app. The server does not start when the list is set and empty, or has an empty entry or one that is no client id, such as `*` |
| `PERMIT_MCP_CONNECT_URL` | `http` | Required with `PERMIT_MCP_ALLOWED_CLIENTS`, and refused without it: the address where people connect their apps instead, such as `https://example.agent.security/mcp/permit`. Whoever comes another way is told so |
| `PERMIT_MCP_PLAN_KEYS` | `http` | Optional: [turns on changes](#turning-on-changes). One or two keys that plans are signed with, of at least 32 characters each, separated by a comma, the current one first. Every replica needs the same ones. They are secrets: make them at random, such as with `openssl rand -base64 32`. `stdio` needs no setting for changes: it can always make them, as far as its API key may |
| `PERMIT_MCP_SWITCHES_FILE` | `http` | Optional: the path of a JSON file with [switches](#switches) that turn off changes, say which organizations may use the server, and block an organization or a member, without a restart. Without it changes are not turned off, and every organization and member may use the server. The server does not start when it is set and empty |
| `PERMIT_MCP_REQUIRE_ENABLED` | `http` | `true` serves only the organizations that have [MCP turned on](#only-where-mcp-is-turned-on) at Permit. The default is `false`: every organization is served, as far as the [switches](#switches) say so. The server does not start when it is set and empty, or is neither `true` nor `false` |
| `PERMIT_MCP_ALLOW_PLAIN_HTTP` | both | `true` accepts `http` and `valkey` URLs to other machines, for a network that you trust. The default is `false` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | both | Optional: the OpenTelemetry collector to send traces to, over OTLP/HTTP. The other [`OTEL_EXPORTER_OTLP_*` variables](https://opentelemetry.io/docs/specs/otel/protocol/exporter/), `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` apply too. The URL must use https like the others when `OTEL_EXPORTER_OTLP_HEADERS` is set or a segment of its path has 16 characters or more, as either can hold a key. The log shows `[redacted]` in place of the value of a header with `key`, `token`, `secret` or `auth` in its name, if it has 8 characters or more, and in place of any other value, or segment of the path of the URL, of 16 characters or more. Without a collector no trace leaves the server |
| `GOMEMLIMIT` | both | Optional: how much [memory](#memory) the process should keep to, such as `921MiB` |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | both | Optional: the proxy for the requests that the server sends to `https` and to `http` URLs, and the hosts that it reaches without one |

This is what a server that only reads needs. Put it into a file, `.env.permit-mcp`, and replace
every value that is not that of your provider. Without the first two lines the server uses Permit's
cloud, and starts all the same. The file holds a secret: let nobody else read it. Git ignores it in
a checkout of this repository. The command below has a shell read the file, so put a value with
special characters in it, such as `$`, `&` or a space, between single quotes.

```sh
PERMIT_API_URL=https://permit.example.com
PERMIT_PDP_URL=https://pdp.example.com
PERMIT_API_AUDIENCE=permit-api
PERMIT_MCP_URL=https://mcp.example.com/mcp
PERMIT_MCP_ISSUER=https://auth.example.com
PERMIT_MCP_JWKS_URL=https://auth.example.com/jwks
PERMIT_MCP_ALGORITHMS=RS256
PERMIT_MCP_TOKEN_URL=https://auth.example.com/token
PERMIT_MCP_CLIENT_ID=permit-mcp
PERMIT_MCP_CLIENT_SECRET=replace-me
```

[Build the command](../README.md#build-the-command), and start it with the settings of the file:

```sh
(set -a && . ./.env.permit-mcp && exec bin/permit-mcp http)
```

It starts without asking the issuer or Permit for anything. In another shell, the first of these
shows `200`, and the second where clients are told to sign in:

```sh
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/readyz
curl -s http://127.0.0.1:8080/.well-known/oauth-protected-resource/mcp
```

## Scopes

Over HTTP, an access token grants scopes. The server accepts no token without `permit:read`, which
is all that reading and [decisions](#decisions) need. To plan a change and to apply it, the token
also needs the scope of the operation. There are two exceptions, as the server makes no change in
either: `permit:read` is enough to see the plan of a change that it
[refuses from this client](security-model.md#who-is-asked-to-confirm) whatever the token grants,
and to plan and apply while a [switch](#switches) turns changes off or blocks the login of the
member.

| Scope | Operations that | Applied with |
| --- | --- | --- |
| `permit:data:write` | change data | `apply_data_change` |
| `permit:policy:write` | change the policy | `apply_policy_change` |
| `permit:delete` | delete an object, take away an assignment or replace something as a whole | `apply_delete` |
| `permit:admin` | administer projects, environments, members and policy guards, and delete them | `apply_admin_change` |

An update of a role, an action, an action group, a resource type, a resource instance, a tenant or a
user needs `permit:delete`, whatever it changes, because the permissions, actions or attributes that
it sends replace all that are there. So does `update_user_invite`, which overwrites the whole invite,
`approve_user_invite`, which can replace the attributes of a user who exists already, and
`update_implicit_grants_conditions`, which can take a derived role away.
`assign_permissions_to_role` and `assign_permissions_to_resource_role` only add some, so
`permit:policy:write` is enough for them.

`update_condition_set` needs only `permit:policy:write`, although new conditions can end access.
`assign_role`, `assign_role_to_user` and `bulk_assign_role` need only `permit:data:write`, because
they are there to give roles, although a role on a resource instance can end a derived role there
that is set not to apply next to a direct one.

The [tool reference](tools.md) has the scope of every tool and operation. `tools/list` shows a caller
only the tools whose scope the token grants, so each apply tool appears once the token has its scope.
`plan_change` is listed with `permit:read`, and a call of it asks for the scope of its operation.

What a client is told depends on what is wrong with its token:

| Answer | When | What a client does |
| --- | --- | --- |
| `400 Bad Request` | The request has more than one `Authorization` header, for example because a proxy adds its own | Reports an error |
| `401 Unauthorized` | There is no token, or it is not valid | Has its user sign in |
| `403 Forbidden` without a challenge | The token was issued to an app that is not in [`PERMIT_MCP_ALLOWED_CLIENTS`](#only-through-the-gateway) | Reports an error |
| `403 Forbidden` with a challenge | The token lacks a scope that the request needs | Asks its user to allow the scopes, and sends the request again with the new token. If the client cannot, the user signs in again and allows them |
| `503 Service Unavailable` | The keys of the issuer cannot be fetched, so nobody can check the token | Tries again later |

Every `401` has a challenge too. A challenge says where to find out how to sign in, and which scopes to
ask for: `permit:read`, the scope that the call needs, and the ones for changes that the token grants
already. This is the one for a token that grants no scope:

```http
WWW-Authenticate: Bearer error="insufficient_scope", resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/mcp", scope="permit:read"
```

Any other `403 Forbidden` without a challenge has nothing to do with the token: the `Host` header is
not that of `PERMIT_MCP_URL` or one of `PERMIT_MCP_ALLOWED_HOSTS`, or the request came from a web page.

## MCP clients

An MCP client signs its user in at your identity provider. Unless it can register itself there, give
your users the client id of a public client that you made for them, and allow the addresses that the
MCP clients have people sent back to. On 2026-12-27 their documentation named these:

| Client | Redirect URI |
| --- | --- |
| [Claude Code](https://code.claude.com/docs/en/mcp) | `http://localhost:PORT/callback`, with the port that the user sets |
| [Claude Desktop](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp) | `https://claude.ai/api/mcp/auth_callback` |
| [Cursor](https://cursor.com/docs/context/mcp) | `http://localhost:8787/callback` for the desktop app, `https://www.cursor.com/agents/mcp/oauth/callback` on the web |
| [VS Code](https://code.visualstudio.com/api/extension-guides/ai/mcp) | `http://127.0.0.1:33418/` and `https://vscode.dev/redirect` |

Claude Desktop connects from Anthropic's cloud, not from the computer of its user. The server has to
be reachable from there, on port 443. The README has
[what your users do](../README.md#a-server-that-someone-runs-for-you).

## Through the Permit MCP Gateway

The [Permit MCP Gateway](https://docs.permit.io/permit-mcp-gateway/overview) can stand between the
clients and a server that runs `permit-mcp http`. It signs each person in at the issuer of the
server and sends their access token along, so a call through it can do no more than that person can.

- Reading and [decisions](#decisions) work. Changes need their [scopes](#scopes), and the gateway has
  to ask for those when a person signs in. It asks for `permit:read`, unless its admin set others
  when [importing this server](https://docs.permit.io/permit-mcp-gateway/guide#3-import-mcp-servers).
  What needs `permit:delete` or `permit:admin` is refused with the scope too, as the gateway
  [does not pass the question on to a person](security-model.md#who-is-asked-to-confirm).
- The gateway also sends a token of its own, in `X-Gateway-Auth`. With `PERMIT_MCP_GATEWAY_JWKS_URL`
  the server checks it and records what it says. It never lets a request in, and a call goes on
  without it, with one that is not valid, and while the keys of the gateway cannot be fetched.
- That URL has to name a host that exists in the gateway. Under any other name, such as that of a
  service inside a cluster, the gateway does not give out its keys. The log of this server then has
  `could not fetch the signing keys` with the issuer `agent-security-gateway`, and the record of
  each call through the gateway says `unchecked`.

### Only through the gateway

The server also accepts tokens that people got without the gateway, unless it has a list of apps. The
gateway signs people in with a client that you made for it at the issuer, and each token names the
client that it was issued to. So name that client, and the address at the gateway:

```sh
PERMIT_MCP_ALLOWED_CLIENTS=client-id-of-the-gateway
PERMIT_MCP_CONNECT_URL=https://example.agent.security/mcp/permit
```

At the issuer, this client has to need a secret, and may have only the grants for the authorization code
and the refresh token, and only the redirect address of the gateway, as people could otherwise get a
token of this client themselves.

- The server compares the client in `azp`, or in `client_id` when there is no `azp`, to the letter,
  once it has checked the token.
- A token of another app gets `403 Forbidden`, on every request and with every version of the
  protocol. No challenge asks the app to sign in again or for more scopes, as neither would help.
- A request without a valid token still gets `401 Unauthorized` and a challenge.
- The body of both starts with the line below, which names your `PERMIT_MCP_CONNECT_URL`. The next line
  is `the app of the access token is not on the list` for the 403, and `no bearer token` or `invalid
  token` for the 401. Not every MCP client shows this to its user. The address is also the
  `resource_documentation` in the metadata that tells clients where to sign in.

  ```text
  This server is not used directly. Connect your app to https://example.agent.security/mcp/permit instead.
  ```

- `X-Gateway-Auth` plays no part in this. A request without it is served when its token is of an app on
  the list.

The log says `only the apps on the list are accepted` when the server starts, with their number in
`apps`. A server whose log does not have that line accepts every app. When the gateway gets another
client, add its id before you change the gateway, and take the old one out after that. Each change
needs a restart. A version of the server that does not know the list accepts every app without a word,
so look for the line also after you go back to an older one.

## Decisions

This holds for `stdio` too. `check`, `check_bulk`, `who_can` and `what_can` ask the PDP with the API
key of the environment, which the server gets from the Permit API as the caller. Permit gives that
key only to a member with write access to the environment, and in some older environments only to one
with admin access. Reading is not enough. A server whose own API key is one of that very environment
uses it, and gets none.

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
one IP address in a minute. All callers of one server share those limits. A question that meets one
gets no decision, and the [log](#logs-and-traces) says so.

## Turning on changes

Without `PERMIT_MCP_PLAN_KEYS`, a server over HTTP only reads: it does not have `plan_change` and the
apply tools. With it, callers can plan changes and apply them, as far as their [scopes](#scopes) and
their permissions at Permit go. `openssl rand -base64 32` makes a key. The keys need a Valkey, for one
replica too:

```sh
PERMIT_MCP_VALKEY_URL=valkeys://valkey.example.com:6379
PERMIT_MCP_PLAN_KEYS=replace-me
```

Read [what a plan guarantees, and what not](security-model.md#what-a-plan-guarantees) first, and
[which clients can delete and administer](security-model.md#who-is-asked-to-confirm).

### Valkey and plans

The Valkey keeps the id of each plan that was used, so that no replica applies it again.

- Set its `maxmemory-policy` to `noeviction`, so that it forgets no id to free memory.
- It can still lose ids when it restarts or fails over. A plan can then be applied a second time,
  but only within its five minutes, and only while the state is still that of the plan.
- While it cannot be reached, nothing is changed. Reading goes on.

Over stdio no Valkey is needed. Each process signs plans with a key of its own and keeps the ids in
memory, so after a restart, plan again.

### Rotating a plan key

A replica signs plans with the first key of `PERMIT_MCP_PLAN_KEYS`, and accepts plans that either
key signed. To replace the key `old` with `new` without refusing a plan, restart all replicas three
times, each time with the next of these values:

1. `old,new`
2. `new,old`
3. `new`, once five minutes have passed since the last replica restarted with `new,old`

## Switches

`PERMIT_MCP_SWITCHES_FILE` names a JSON file with switches, which work without a restart. This one
turns changes off, and lets the members of one organization use the server:

```json
{
  "changes": false,
  "organizations": ["3f1c9a52-7d0e-4b86-9c2f-5a8e1d6b4f70"]
}
```

- `changes` says whether changes can be planned and applied. `true` alone does not turn them on:
  without [`PERMIT_MCP_PLAN_KEYS`](#turning-on-changes) the server only reads, whatever the file says.
- `organizations` has the ids of the organizations whose members may use the server. `["*"]` stands for
  every organization, and `[]` for none.

Both fields are required. A third one, `blocked`, is optional. It shuts out an organization or a single
member, while everybody else goes on:

```json
{
  "changes": true,
  "organizations": ["*"],
  "blocked": {
    "organizations": ["3f1c9a52-7d0e-4b86-9c2f-5a8e1d6b4f70"],
    "members": ["auth0|0123456789abcdef", "8b7d2f04-1c3e-4a59-b6d8-0e9f7a21c5d3"]
  }
}
```

- `blocked.organizations` has the ids of organizations that may not use the server, whatever
  `organizations` says. `"*"` is not allowed here: `"organizations": []` shuts out all of them.
- `blocked.members` has the ids of members who may not use the server, in any organization. Each entry is
  one of two ids, and the [record](#logs-and-traces) of a call that acted in an organization has both.
  Put in both:
  - `member_id` is the id of the member at Permit, a UUID, in lower or upper case. It stops them with
    every login that Permit knows as this member. Somebody with a second account at Permit is another
    member there, with an id of its own.
  - `member` is the `sub` of their access token, and has to match to the letter. It stops this one login,
    before anything is asked of Permit.

  The server cannot tell when an entry names nobody.

Each of the two lists can be left out. No field besides these is allowed, so that a typing mistake
cannot open the server. The file can have up to 64 KiB.

The server reads the file when it starts, and does not start when the file is missing or wrong, or when
the setting is there and empty. Then it reads it again every 10 seconds. When the file is missing or
wrong then, the last good one holds.

### What a caller sees

- **Changes are off.** `plan_change` and the apply tools refuse, also for a plan that was made before,
  and nobody is asked to confirm it or to grant a [scope](#scopes) for it. The plan is not used up: it
  works if changes are on again before it expires. The list of tools stays the same, and reading goes
  on.
- **The organization is not listed.** Every tool that works in an organization refuses, and says that
  the server is not open to this one. It does not say which ones are listed. `whoami` still shows the
  caller's organizations with their ids, so that they can ask you for access, and what they have been
  granted there, but it lists no projects.
  `search_operations` and `describe_operation` work in no organization, so they still answer.
- **The organization is blocked.** This is the same as when it is not listed. The text is the same too:

  ```text
  This server is not open to this organization. Whoever runs the server decides which organizations may use it. To ask them for access, call whoami for the id of the organization.
  ```

- **The member is blocked.** Every tool refuses, and `whoami` too, and nobody is asked to grant a scope.
  They can still sign in and list the tools. With a login whose `member` is not in the list, a call is
  refused like this once Permit has said who the member is. `search_operations` and `describe_operation`
  do not ask, so they still answer, and a call that fails before that gets its usual answer, such as for
  a wrong input or a missing scope. None of this shows anything of an organization. The text gives no
  reason, and names Permit's support, also when you run the server yourself:

  ```text
  This server is not open to you, and this call did nothing. Do not call it again. Tell the person to write to Permit's support at support@permit.io.
  ```

- **One of several organizations is listed.** A member of several still has to say which one a call is
  for. The server does not take the listed one by itself, as an edit of the list would then move their
  calls to another organization without telling them. In the listed one, `read` can list all
  organizations of the member, with the plan and the limits of each (`list_organizations`), and what
  the member has been granted in them (`get_authenticated_member`).

The tools for [decisions](#decisions) put `There is no decision, and this is not a denial.` before
either text.

A call asks for the member and the organization when it begins. An apply asks for every switch once
more, right before it uses up its plan. After that no switch stops it: the write is sent, finished and
read back. The [record](#logs-and-traces) of a call that a switch refused has the outcome `refused`.

### Editing the file

Each replica reads the file for itself, so for up to 10 seconds one can still do what another refuses.

In Kubernetes, mount the ConfigMap as a folder, and name the file in it. Never mount it with `subPath`:
such a mount gets no updates. An edit of the ConfigMap gets into each pod at a time of its own, which
[takes up to two minutes](https://kubernetes.io/docs/tasks/configure-pod-container/configure-pod-configmap/#mounted-configmaps-are-updated-automatically)
unless your cluster is set up differently, and then come the 10 seconds. Changing an annotation of a pod
has Kubernetes update its files at once. Change it on the pods that run: one in the template of the
Deployment starts a rollout.

To see that an edit has arrived, look for its line in the log of each replica:

- `the switches are set`, at the level Info, when the server starts and when an edit has arrived. It
  has `changes`, in `organizations` how many ids are listed, and in `every_organization` whether the
  list is `["*"]`. When the file has `blocked`, `blocked_organizations` and `blocked_members` say how
  many ids each list has, so a member with both ids counts twice. `blocked_member_ids` says how many
  different ones of `blocked.members` are UUIDs, as every `member_id` is. Look at it after an edit: a
  `member_id` that is no UUID, such as one with a digit missing, counts as a `member` and blocks nobody.
  With a provider whose `sub` is a UUID, those count here too. The line does not say which ids it means.
- `the switches cannot be read, so the last ones hold`, at the level Warn, when the file is missing or
  wrong. It has the `reason`, and comes once for each edit that is wrong. When the name `blocked` is
  misspelt, or any field comes twice, the reason names only the two fields that are required.

A server whose log has neither line has no switches, such as when the name of the setting is misspelt.

A version of the server that does not know `blocked` refuses the file as wrong: it does not start with
it, and one that runs goes on with the switches from before the edit. So update every replica before you
add the field. Before you go back to such a version, take the field out, and list in `organizations`
only the ones that may use the server. That version cannot shut out a single member.

## Only where MCP is turned on

An organization at Permit has a setting of its own for MCP, which is off until an owner turns it on.
With `PERMIT_MCP_REQUIRE_ENABLED=true` the server works only in organizations where it is on. This is
for a server that is open to the members of many organizations, as somebody can get in because of one
of theirs and then name another. A server that you run for your own organization does not need it.

The server reads `mcp_enabled` in the answer with which Permit confirms the organization of a call, so
it sends no further request for it, and a change counts from the next call. When Permit does not send
the field, MCP counts as off. So do not use this setting with a Permit that does not have the field:
every tool that works in an organization would refuse. When the answer cannot be read, the call does
nothing either, and says that Permit cannot be reached.

- **Every tool that works in an organization** refuses where MCP is off, with this text. The
  [record](#logs-and-traces) of the call has the outcome `refused` and the organization:

  ```text
  MCP is turned off for this organization, and this call did nothing. An owner can turn it on in Permit, under Settings, MCP. Tell the person, and do not call again for this organization until they say that it is on.
  ```

  The tools for [decisions](#decisions), `check`, `check_bulk`, `who_can` and `what_can`, put `There is
  no decision, and this is not a denial.` before it.
- **An apply** asks once more, right before it uses up its plan. When MCP was turned off since the plan,
  nothing is written, and the plan works if MCP is on again before it expires.
- **`whoami`** still answers. With this setting it has `mcp_enabled`, `true` or `false`, for each
  organization, and leaves it out for one of which the server has only the id. For an organization where
  MCP is off it shows no projects, and this note:

  ```text
  MCP is turned off for this organization. An owner can turn it on in Permit, under Settings, MCP.
  ```

- **`search_operations` and `describe_operation`** work in no organization, so they still answer.
- **A member of several organizations** still has to say which one a call is for, also when MCP is on in
  only one. In that one, `read` can still show the member their own access in the others: all of their
  organizations with the plan and the limits of each (`list_organizations`), and what they were granted
  in each (`get_authenticated_member`).

The [switches](#switches) go before this setting. When several things hold, the caller is told the
first of these: the member is blocked, the organization is not listed or is blocked, MCP is off, changes
are off. That is so for a caller who granted the [scope](#scopes) that the call needs. Without the scope
for a change, the server asks Permit nothing yet, so it says only that changes are off, or asks for the
scope.

The log says `only organizations with MCP turned on are served` when the server starts, at the level
Info. A server whose log does not have that line serves every organization that the switches let in.
That is so when the variable is not set or its name is misspelt, and with a version of the server that
does not know the setting.

## Limits

These hold for `stdio` too, but for the last paragraph. Each caller can make 30 calls of tools at
once and then 120 a minute, and all members of an organization together 100 at once and then 600 a
minute. A call may take 50 seconds, as many clients and proxies wait no longer than a minute. One
that waits over stdio for a person to confirm a change may take as long as the plan is valid.

`read` lists 30 items at a time unless it is asked for more, and up to 100, or 1000 where the Permit
API allows it. A result has at most 64 KiB of data. It says when something is left out, and for a
list how to get the rest. One object of more than 64 KiB is not shown. When the Permit API cannot be
reached, or answers with 429 or a server error, the tools ask it up to three times. A write is sent
once.

When 10 requests in a row to the Permit API, the PDP or the token endpoint fail, because there is no
connection, no answer in time or one with a status from 502 up, the server sends that service
nothing for 5 seconds. Calls that need it fail at once. Then one request goes through, to see
whether the service is back. A 500 does not count, as it can be about that one request.

Every replica counts the calls of tools for itself, unless `PERMIT_MCP_VALKEY_URL` is set. Then all
replicas count them together: 30 calls of a caller in each 15 seconds, and 100 of an organization in
each 10. When the Valkey cannot be reached, a replica logs a warning, counts for itself for 10
seconds and then asks the Valkey again, so the server starts and reads without it. The Valkey gets
the counts under hashes of the caller and the organization, and nothing else of them.

Over HTTP there is a limit on all requests of a caller too, whatever they ask for: 200 right after
one another and then 600 a minute, and no more than 20 that are being served. The server answers
`429 Too Many Requests` to the others before it reads them. Every replica counts these for itself.
The headers of a request can have 64 KiB, and its body as well. In a body, no more than 32 objects
and lists can be inside one another.

## Memory

This holds for `stdio` too. An answer of Permit can take up to 60 times its size in memory, so the
server limits what the answers for all its calls take together: half of `GOMEMLIMIT`, but at least
416 MiB, and 512 MiB without that setting. A request that is under way counts as 4 MiB, the size of
the longest answer that the server reads. The answers for one plan may take 128 MiB, and they count
three times, because the plan also holds what it compares and shows of them.

1 GiB is enough for a replica, and with half of that one plan with long answers could take it all.
Set `GOMEMLIMIT` to 90% of what its container may take, which is `921MiB` then, as the server does
not find that out by itself. Up to 115 requests to Permit can then be under way at once, and up to 86
of them for one organization.

A call that finds no room waits for up to 3 seconds in all. Then it is refused with the outcome
`limited` and told to try again. `a tool call failed` in the log has the reason: there is no room in
the memory for answers. A change is refused only before it is sent, and its plan can still be used.
After that, the result says that Permit made the change and that it could not be read back. When
there is often no room, give each replica more memory, or run more of them.

An apply tool holds the answers from before the change until it ends, beside those that it reads
after it. So with 1 GiB, a change of an object whose answers take more than about 75 MiB is made and
cannot be read back, also when the server does nothing else. More memory helps there too.

The calls of one organization get no more once they hold three times what would still be free. So
one organization alone can take three quarters, and some stays free for the others. This holds for
every organization: one whose own large calls overlap can be refused too. Only a call that is alone
in its organization can take more, and two such calls with very long answers can take all. A call
counts for its organization once the server has asked Permit who the member is. While Permit is slow
to answer that, many calls of one organization can take all the room, and the calls of others are
refused until it has answered. While several organizations make many large calls, a plan that reads
a lot can still be refused.

Members of the same organization share what it gets. One with many large calls at the same time can
take all of that, and so can one plan with very long answers. Until they end, other calls in that
organization can be refused, small reads too. The [records of the calls](#logs-and-traces) show
which member that is.

## Logs and traces

The server logs to stderr: `http` in JSON, and `stdio` as text. Each call of a tool has one record,
`tool call`, with the time, organization, member, member id, client, tool, operation, target ids, tier,
outcome, confirmation, duration and trace id, and nothing of its input or result. The outcome is `ok`,
`unknown_tool`, `invalid_input`, `missing_scope`, `limited`, `refused`, `unavailable`, `canceled`,
`failed` or `unknown`, for a write of which nobody knows whether Permit carried out all of it, or
that Permit carried out in another organization of the member. For a write, `ok` means that Permit
took it: with some, such as a copy of an environment, Permit goes on after its answer. The operation
in the record of `read`, `describe_operation`, `plan_change` and the apply tools is the one that the
call names, once it is known to exist. A call with `missing_scope` ends before that, and its record
has the operation of the tool, such as `catalog.plan`.

Three more outcomes are about [the question to a person](security-model.md#who-is-asked-to-confirm):
`asked` for a call that ended with the question, `declined` when they said no, and `dismissed` when
they closed it or gave no answer that counts. The answer comes with a call and a record of its own.
Over stdio with the version 2025-11-25 of the protocol, the question, the answer and the write are
one call. The confirmation is `person` when the client answered that they confirmed the change,
`asked` when the server asked and no yes came that counts, `cannot_ask` when they should have
confirmed it and the client cannot ask them, and empty for all other calls.

- The member is the `sub` of the access token. Over stdio there is no member and no client.
- The member id, `member_id`, is the id of the member at Permit, as `whoami` shows it. It is the same
  with every login that Permit knows them by. It is there once Permit has said who the member is, also
  when the call is refused after that or they still have to choose an organization. It is empty when
  Permit was not asked, as by `search_operations`, and over stdio.
- The target ids are the organization, and what the call named in the path of the operation, such as
  a project or an environment, by its id (a UUID). An apply tool adds the ids of the project, the
  environment and the objects that the change finds there, also when the call has their keys.
  Nothing else that a call names by a key is there, and neither is the rest of the body of a write,
  such as the user and the role of a new assignment.
- The duration is how long the call took, in nanoseconds in JSON. It includes the requests to Permit
  and, when the question to a person is a part of the call, the time until they answered. The access
  token is checked before the call begins. A call that never began, such as one that was canceled
  over stdio while it waited for its turn, has about 0.

With `PERMIT_MCP_GATEWAY_JWKS_URL`, the record of a call that came with a gateway's token also has
the field `gateway`. It is `valid`, `invalid`, or `unchecked` when the server did not have the keys
of the gateway, because they could not be fetched or were still on their way. For an invalid one, the
line `refused the token of a gateway` in the log has the reason. Only for a valid token are there
`gateway_host`, `gateway_person` and `gateway_token_id`: the host of the gateway, the person who
signed in there, and the id of the token, which many calls share.

A call over HTTP that is refused for a header, such as one that names another tool, has a
`tool call` record too, with the outcome `invalid_input` and no tool. A request that is refused
before the server has decoded its body, or that calls no tool, has none. For most of them, the log
has one of these:

- `refused an access token`, with the reason, when the token is not valid or does not grant
  `permit:read`, when its app is not on [the list](#only-through-the-gateway), when the signing keys
  of its issuer cannot be fetched, and when a request has more than one `Authorization` header: 60
  times for each reason and then once a second at most. The line about an app that is not on the
  list also has its id in `client`.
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

`a tool call failed` has the reason of a failure that the caller is told less about. API keys, tokens
and the secrets of the settings, if they have at least 8 characters, are taken out of everything that
the server writes there.

An alert can search the log for these texts, as a test fails when one of them changes:

| Text | What it says |
| --- | --- |
| `could not fetch the signing keys` | The issuer, or the gateway, gives no keys. The ones that the server has can be used for an hour |
| `a shared limit cannot be counted, so it is counted in memory` | The Valkey cannot be reached, so this replica [counts for itself](#limits) |
| `only the apps on the list are accepted` | The server has started with a [list of apps](#only-through-the-gateway). One that starts without this line accepts every app |
| `only organizations with MCP turned on are served` | The server has started with [`PERMIT_MCP_REQUIRE_ENABLED`](#only-where-mcp-is-turned-on). One that starts without this line does not look whether MCP is on |
| `the app of the token is not on the list` | Somebody comes another way than [through the gateway](#only-through-the-gateway). When there are many and `client` is the same in all, the gateway may have got another client, and then nobody gets in |
| `the switches cannot be read, so the last ones hold` | An edit of the [switches](#switches) does not act |
| `a tool call failed`, and in its reason: | |
| `token exchange`, `the client id or secret of this server` or `at the provider` | The provider gave no token for Permit. The reason names its answer |
| `the Permit API answered with the status`, `the connection to the Permit API failed` or `the request to the Permit API failed` | The Permit API is slow or down, or it refused the request |
| `the PDP gave no decision` | The PDP is slow or down, it limits this server, or its answer cannot be read |
| `the claim of a plan` | The Valkey cannot be reached, so the plan was not applied |
| `there is no room in the memory for answers` | Too many long answers at once: see [Memory](#memory) |

A client of `stdio` does not have to read stderr: its calls go on without that. Up to 1024 lines
wait to be read, and the log says how many are missing after them. When the server ends, it waits
up to one second for the rest to be read. `http` drops no line: when nothing reads its stderr, its
calls wait.

Each call has a trace, whose id is in its record. Its first span has the tool in `gen_ai.tool.name`
and the version of the protocol that the call is served with in `mcp.protocol.version`, once the
server knows them, and the outcome in `error.type`, unless that is `ok` or `asked`. The traces leave
the server only when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` names a
collector.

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

`permit-mcp version` in the image names the commit of the checkout. Run the server with the
[settings](#settings) in a file, `.env.permit-mcp`, of `NAME=value` lines. Docker takes each value as
it is, so leave out the quotes that a shell needs:

```sh
docker run --rm permit-mcp version
docker run --rm --read-only --cap-drop=ALL --stop-timeout 135 \
  --publish 127.0.0.1:8080:8080 --env-file .env.permit-mcp permit-mcp
```

For one local client over stdio, with the API key of your environment:

```sh
docker run --rm -i --env PERMIT_API_KEY permit-mcp stdio
```
