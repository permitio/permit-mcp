# Keycloak for Permit MCP

`permit-mcp http` serves people who sign in at an identity provider. When you run Permit on-prem, that
is Keycloak. This page is for whoever runs it. It sets up what the MCP server needs there:

1. A member signs in to Keycloak from an MCP client. The client gets a token that is good for the MCP
   server only.
2. The MCP server checks that token, and has Keycloak exchange it for one for the Permit API, with the
   same member in it. The client never sees the second token.

## What was tested

Scripts tested this on Keycloak 26.8.4:

- The file was imported into a new Keycloak. The commands below also added its scopes and clients to a
  realm that existed, with `docker exec` instead of `kubectl exec`.
- In both realms, a member signed in, and their token was exchanged the way the MCP server does it.
- Keycloak refused a sign-in at `mcp-client` without PKCE or to another address, one at `permit-api`
  without PKCE, the device flow, self-registration, and an exchange with a wrong secret or for another
  audience.
- A refresh token worked only once, also one of `offline_access`. In the realm that existed, it worked
  twice until **Revoke Refresh Token** was on.
- A client that was added to the imported realm for something else got no token for the MCP server.
- Ways around the server were tested on the realm that this one is made from.

The MCP server also ran with this realm, the Permit API and a PDP, all on one computer (PER-21789).

This was not tested yet:

- An on-prem installation of Permit with this realm. Try the whole setup on a test system first.
- A real MCP client app, and how it finds the sign-in page of a Keycloak that is served under a path, as
  in `https://permit.example.com/auth`.
- Any other version of Keycloak. Use 26.8.2 or later.

## What is in the file

[`permit-realm.json`](permit-realm.json) is a realm named `permit`, with three clients:

| Client | What it is |
| --- | --- |
| `mcp-client` | The MCP clients of your members. It is public, so it has no secret, and has to use PKCE. Members are asked once before it gets access |
| `https://mcp.example.com/mcp` | The MCP server. It can exchange tokens, and nobody can sign in with it. Its client id is the URL of the MCP server |
| `permit-api` | The Permit API and its dashboard. It is public too, and has to use PKCE. An exchange has to name an existing client as the audience, and this is it |

and with these client scopes:

| Scope | On `mcp-client` | What it does |
| --- | --- | --- |
| `permit-mcp-audience` | default | Makes a token one for the MCP server |
| `permit:read` | default | Allows reading and decisions |
| `permit:data:write`, `permit:policy:write`, `permit:delete` | optional | Allow changes, as the [scopes of the server](../../docs/operating.md#scopes) say |
| `permit:admin` | optional | Is for administering Permit. Never make it a default |
| `basic`, `profile`, `email` | `basic` is default | Keycloak's own, cut down. A realm file with client scopes has to bring them |

Keycloak adds `offline_access` to the realm itself. `mcp-client` may ask for it, because some MCP
clients always do, and their sign-in would fail without it. A client that gets it stays signed in after
the browser session has ended. That ends when it was not used for 30 days, which is Keycloak's default,
or when you take it back: in the admin console, under **Consents** of the member.

All MCP clients share `mcp-client`, so Keycloak asks a member once for each scope, not for each app.
After they allowed `permit:admin` in one app, another program on their computer can get it without a
question while they are signed in. If nobody is to administer Permit through MCP, remove `permit:admin`
from the optional scopes of `mcp-client`.

The file has no users, no secret and no keys: Keycloak makes the keys and the secret of the MCP server
when it imports the file. It sets no rules for passwords, second factors or lockout either. Set your
own before people sign in.

## Which way to go

The dashboard and the MCP server must use the **same realm**, because Permit knows a member by their id
there, and the same person has another id in another realm.

- Permit is installed, and its dashboard has a realm, `permit-platform` in Permit's installer:
  [add to that realm](#add-to-a-realm-that-exists). This is the usual case.
- You start with an empty Keycloak, such as for development:
  [import the file](#import-into-a-new-keycloak).

> [!WARNING]
> Never import a realm file over a realm that you use. `kc.sh import` replaces a realm of the same name,
> with its users, unless you add `--override false`. That is why the realm in the file is not named
> `permit-platform`: do not rename it to that.

## Add to a realm that exists

You need `kubectl`, `jq` and the admin of Keycloak's `master` realm. The commands use the names of
[Permit's installer](https://docs.permit.io/how-to/deploy/on-prem/management/). Run them in one shell,
in this directory. Back up the database of Keycloak first.

**1. Check the version and sign in.** Older packages of Permit have an older Keycloak: upgrade first when
the first command shows less than 26.8.2. The second asks for the password. The last block makes the
command `kcadm` for the steps below. It reads nothing from the terminal, or it would take the lines that
you paste after it:

```sh
kubectl exec -n permit-platform deploy/keycloak -- /opt/keycloak/bin/kc.sh --version
```

```sh
kubectl exec -it -n permit-platform deploy/keycloak -- /opt/keycloak/bin/kcadm.sh config credentials \
  --config /tmp/kcadm.config --server http://localhost:8080 --realm master --user admin
```

```sh
REALM=permit-platform
kcadm() {
  if [ -t 0 ]; then kcadm "$@" < /dev/null; return; fi
  kubectl exec -i -n permit-platform deploy/keycloak -- \
    /opt/keycloak/bin/kcadm.sh "$@" --config /tmp/kcadm.config
}
```

**2. Find the client of the Permit API.** These list who puts which audience into tokens, first the
clients and then the client scopes:

```sh
AUDIENCES='.[] | (.clientId // .name) as $of | .protocolMappers[]?
  | select(.protocolMapper == "oidc-audience-mapper" or .config["claim.name"] == "aud")
  | [$of, .config["included.client.audience"] // .config["included.custom.audience"] // .name] | @tsv'
kcadm get clients -r "$REALM" | jq -r "$AUDIENCES"
kcadm get client-scopes -r "$REALM" | jq -r "$AUDIENCES"
```

Look for the audience that the Permit API expects, which is the one in the dashboard's tokens. It has to
be the id of a client in this realm. If a **client scope** carries it, stop: see the
[rules](#rules-that-keep-it-safe).

**3. Make your copy of the file**, with your two values. `MCP_URL` is the URL that MCP clients will use, to
the letter. `API_CLIENT` is what you found in step 2:

```sh
MCP_URL=https://mcp.example.com/mcp
API_CLIENT=permit-api
```

```sh
jq --arg url "${MCP_URL:?}" --arg api "${API_CLIENT:?}" \
  'walk(if . == "https://mcp.example.com/mcp" then $url elif . == "permit-api" then $api else . end)' \
  permit-realm.json > my-realm.json
```

**4. Add the scopes and the two clients.** This takes only those out of the file. It stops at the first
error, and Keycloak refuses one that exists already:

```sh
(
  set -e -o pipefail
  for scope in permit-mcp-audience \
    permit:read permit:data:write permit:policy:write permit:delete permit:admin; do
    jq --arg name "$scope" '.clientScopes[] | select(.name == $name)' my-realm.json |
      kcadm create client-scopes -r "$REALM" -f -
  done
  for client in "$MCP_URL" mcp-client; do
    jq --arg id "$client" '.clients[] | select(.clientId == $id)' my-realm.json |
      kcadm create clients -r "$REALM" -f -
  done
)
```

The dashboard's client stays as it is, and so do the default scopes of the realm. After an error, delete
in the admin console what was added, which is at most the two clients and the six scopes, and run the
step again. Without a scope that it needs, a client would be made all the same. Deleting them also undoes
the step.

**5. Check the realm.** The first command has to show `external` or `all`, and `RS256`. If it shows
`false` for `revokeRefreshToken`, see the [rules](#rules-that-keep-it-safe). The second has to show
`null` or nothing, and the third no role:

```sh
kcadm get "realms/$REALM" --fields sslRequired,defaultSignatureAlgorithm,revokeRefreshToken
kcadm get "realms/$REALM" | jq .attributes.allowedProtocolMapperTypesForClientAdministrators
kcadm get-roles -r "$REALM" --cclientid "$API_CLIENT"
```

Then look at the two new clients, and at every client whose tokens the Permit API accepts:

```sh
kcadm get clients -r "$REALM" | jq --arg url "$MCP_URL" --arg api "$API_CLIENT" '.[]
  | select((.clientId | IN($url, "mcp-client", $api)) or any(.protocolMappers[]?.config;
      .["claim.name"] == "aud" or
      ([.["included.client.audience"], .["included.custom.audience"]] | index($api))))
  | {clientId, redirectUris, directAccessGrantsEnabled, implicitFlowEnabled,
     deviceFlow: (.attributes["oauth2.device.authorization.grant.enabled"] // "false"),
     pkce: .attributes["pkce.code.challenge.method"],
     defaultClientScopes, optionalClientScopes}'
```

- The client of the MCP server and `mcp-client` have to have the scopes that they have in the file.
- The others, such as the dashboard's, have to have `false` for `directAccessGrantsEnabled`,
  `implicitFlowEnabled` and `deviceFlow`, and only https URLs of the dashboard. If not, correct that
  first: a program could get a token for the Permit API there without the MCP server, such as with a
  member's password.
- `mcp-client` and the dashboard's client have to have `S256` for `pkce`. If the dashboard's has not, see
  [the rules](#rules-that-keep-it-safe).

Then [get the secret](#the-secret-of-the-mcp-server).

## Import into a new Keycloak

1. Replace the examples in the file:

   | Example | Replace it with |
   | --- | --- |
   | `https://mcp.example.com/mcp`, in two places | The URL of the MCP server, to the letter as clients use it |
   | `https://permit.example.com/callback` | Where the dashboard has people sent after they signed in |
   | `permit-api`, everywhere | The audience that your Permit API expects, when it is another |

2. In the admin console, choose **Create realm** and give the file as the **Resource file**. It refuses a
   realm that exists.
3. Make the users, or connect your directory.

## The secret of the MCP server

Keycloak made it. In the admin console it is under **Clients**, the client with the URL of the MCP
server, **Credentials**. **Regenerate** there makes a new one. Or print it, in the shell of
[step 1](#add-to-a-realm-that-exists). After an import, first set `REALM=permit` there, and `MCP_URL` to
the URL of the MCP server:

```sh
ID=$(kcadm get clients -r "$REALM" -q clientId="$MCP_URL" --fields id --format csv --noquotes)
kcadm get "clients/$ID/client-secret" -r "$REALM"
```

When you are done there, remove the sign-in of the admin, which step 1 left in the pod:

```sh
kubectl exec -n permit-platform deploy/keycloak -- rm -f /tmp/kcadm.config
```

Whoever has the secret and the token of a member can act as that member at Permit. Keep it where you
keep other passwords.

## Settings of the MCP server

For the realm `permit-platform` of an installed Permit. For the realm of the file, write `permit` in its
place, here and below, and the address of your Keycloak:

```sh
PERMIT_API_URL=https://permit.example.com
PERMIT_PDP_URL=https://pdp.example.com
PERMIT_API_AUDIENCE=permit-api
PERMIT_MCP_URL=https://mcp.example.com/mcp
PERMIT_MCP_ISSUER=https://permit.example.com/auth/realms/permit-platform
PERMIT_MCP_JWKS_URL=https://permit.example.com/auth/realms/permit-platform/protocol/openid-connect/certs
PERMIT_MCP_ALGORITHMS=RS256
PERMIT_MCP_TOKEN_URL=https://permit.example.com/auth/realms/permit-platform/protocol/openid-connect/token
PERMIT_MCP_CLIENT_ID=https://mcp.example.com/mcp
PERMIT_MCP_CLIENT_SECRET=replace-me
```

- Set `PERMIT_API_URL` and `PERMIT_PDP_URL`. Without the first the server uses Permit's cloud, and
  with it alone it does not start. A PDP that you run yourself answers for
  [one environment](../../docs/operating.md#decisions).
- `PERMIT_API_AUDIENCE` is the client of the Permit API, `API_CLIENT` above.
- `PERMIT_MCP_URL` and `PERMIT_MCP_CLIENT_ID` are the same.
- `PERMIT_MCP_ISSUER` has to be what the realm calls itself, with no slash at the end:

  ```sh
  curl -s https://permit.example.com/auth/realms/permit-platform/.well-known/openid-configuration |
    jq -r .issuer
  ```

- The server only reads until you also set `PERMIT_MCP_PLAN_KEYS`, which
  [turns on changes](../../docs/operating.md#turning-on-changes).

Inside the cluster, the server can reach Keycloak directly. The issuer stays the public one:

```sh
PERMIT_MCP_JWKS_URL=http://keycloak:8080/realms/permit-platform/protocol/openid-connect/certs
PERMIT_MCP_TOKEN_URL=http://keycloak:8080/realms/permit-platform/protocol/openid-connect/token
PERMIT_MCP_ALLOW_PLAIN_HTTP=true
```

The last line is needed for `http` to another machine. It holds for every URL of the server. The secret
and the tokens of members then cross the network in the clear, so use it only on a network that you
trust.

The Permit API has to trust the same realm. In Permit's installer it does so for `permit-platform`. If
your Permit uses another identity provider, see `backend.env` in the
[reference](https://docs.permit.io/how-to/deploy/on-prem/reference/).

Members give their MCP client the URL of the MCP server and the client id `mcp-client`, without a
secret. Keycloak sends them back only to `/callback` on their own computer, at any port. If a client uses
another path or address, add exactly that under **Valid redirect URIs** of `mcp-client`, without a
wildcard. `127.0.0.1`, `localhost` and `[::1]` are three addresses. Leave the port out: with one, only
that port works.

## Rules that keep it safe

The Permit API accepts every token of this realm that has its audience, whichever client asked for it. So
the settings of the realm decide who can get one without the MCP server.

- **No client scope carries the audience of the Permit API.** A client that can ask for the scope would
  get such a token itself. Put an **Audience** mapper on each client that needs it instead: the
  dashboard's and the MCP server's.
- **Only MCP clients have `permit-mcp-audience` and the `permit:` scopes.** The MCP server accepts a token
  of any client that can get them. So they are no default scopes of the realm: Keycloak would give them
  to every client that you add.
- **The client of the Permit API has no roles of its own.** Keycloak's scope `roles` puts a client into
  the audience of every member who has a role of it, at any client with **Full scope allowed**.
- **The dashboard's client has only https URLs of the dashboard as redirect URIs**: no `localhost`, no
  wildcard. **Direct access grants**, **Implicit flow** and **OAuth 2.0 Device Authorization Grant** are
  off. Any program could use its public client id otherwise.
- **The dashboard's client has to use PKCE**, as the file sets: **Proof Key for Code Exchange Code
  Challenge Method** is `S256`. Without it, whoever gets hold of a code from a sign-in can have a token for
  the Permit API. Permit's dashboard sends `S256`. In a realm that existed before, set it for the
  dashboard's client, and check on a test system that people can still sign in.
- **A refresh token works only once.** The file sets that. In a realm that existed before, turn on
  **Revoke Refresh Token** in **Realm settings** > **Tokens**, with 0 for **Refresh Token Max Reuse**.
  Otherwise, whoever copies the refresh token of an MCP client can use it unnoticed, beside the client.
  The setting holds for every client of the realm, so check on a test system that the dashboard still
  keeps people signed in.
- **Pin the hostname of Keycloak** (`KC_HOSTNAME`) to its public URL. Otherwise the issuer changes with
  the address that a request came to, and the exchange fails.
- **Sign with RS256**: leave the default algorithm of the realm there. The MCP server accepts no HS512.
- In the policies for client registration, keep **Consent Required** and **Full Scope Disabled**.
- Leave **Allowed protocol mapper types for client administrators** in the settings of the realm empty.
  With the wrong type there, whoever registers a client can sign in as any member. After it was set,
  delete the clients that were registered meanwhile.
- Leave Keycloak's experimental features `cimd` and `resource-indicators` off. With `cimd`, a client can
  give itself any client scope of the realm.

A token for the Permit API that was already issued works until it ends, even when the member has signed
out or was disabled. For one that the MCP server got, that is at most five minutes.

## Letting MCP clients register themselves

Some MCP clients can register at Keycloak instead of using `mcp-client`. Keycloak refuses that as it is
shipped, and it is safer to leave it so. If you open it, anyone who can reach Keycloak can:

- make clients with any name, which members then see when they are asked for access;
- make a client that gets tokens for the MCP server for itself, where no member signed in or was asked;
- turn on the device flow for them, with which a member can be talked into signing in for someone else;
- fill the realm up to its limit of 200 clients, so that nobody else can register.

To open it, in the admin console:

1. **Clients** > **Client registration**, the policies for anonymous access, **Trusted Hosts**: turn off
   that the host that sends the request must match. Leave on that the URIs of the client must match. Add
   the hosts that clients may send people back to, such as `127.0.0.1` and `localhost`.
2. **Allowed Client Scopes** there: add `openid`, which some clients ask for. Add no other scope.
3. **Client scopes**: set the assigned type of `permit-mcp-audience` and `permit:read` to **Default**, and
   of the other `permit:` scopes to **Optional**. Every client that is made after that gets the default
   ones. It gets the optional ones too, unless it names scopes when it registers: then it has only those,
   and Keycloak answers `invalid_scope` when it asks for more. Add the missing scopes to that client
   yourself. A client that you add for something else gets them all: remove them from it.
4. At the proxy in front of Keycloak, let only `clients-registrations/openid-connect` of the realm
   through, and refuse the other paths under `clients-registrations/`. On `default`, a client can choose
   how long its tokens last. This was not tested.
5. Require PKCE, which Keycloak does not do for these clients. In **Realm settings** > **Client
   policies**, add this under **Profiles**, in the JSON editor, to what is there:

   ```json
   {
     "name": "pkce",
     "executors": [{ "executor": "pkce-enforcer", "configuration": { "auto-configure": true } }]
   }
   ```

   and then this under **Policies**:

   ```json
   {
     "name": "pkce-for-public-clients",
     "enabled": true,
     "conditions": [{ "condition": "client-access-type", "configuration": { "type": ["public"] } }],
     "profiles": ["pkce"]
   }
   ```

   Leave `auto-configure` on: without it, registration is refused. The policy covers **every** public
   client of the realm, the dashboard's too. Permit's dashboard uses PKCE with S256. Check on a test
   system that yours does: if it does not, nobody can sign in to it any more.

## When it does not work

The server logs why it refused a token as `refused an access token`, and why a call failed as
`a tool call failed`, each with a `reason`. Keycloak logs its own reason, at
`kubectl logs -n permit-platform deployment/keycloak`. After a correction in Keycloak, wait 30
seconds: for that long, the server does not repeat a token exchange that Keycloak refused.

| What one sees | Why | What to do |
| --- | --- | --- |
| Keycloak shows an error about `redirect_uri` | The client uses an address that `mcp-client` does not have | Add it, as [above](#settings-of-the-mcp-server) |
| The client reports `invalid_scope` | It asks for a scope that `mcp-client` does not have | Add the scope to the client as optional, but never one with the audience of the Permit API |
| The client reports `not_allowed` | It asks for `offline_access`, and the user lacks the role of that name | Give the user the default roles of the realm |
| 401 again after sign-in, `the issuer of the token is not configured` | `PERMIT_MCP_ISSUER` is not what the token says: a slash, a host, or a hostname that is not pinned | Compare it with the issuer that the realm shows, and set `KC_HOSTNAME` |
| 401, `the token is not for this server` | The client lacks `permit-mcp-audience`, or its URL is not `PERMIT_MCP_URL` to the letter | Add the scope as default, or correct the mapper |
| 401, `the token is for the Permit API too` | A client scope carries the audience of the Permit API | Take it out: this is the first of the [rules](#rules-that-keep-it-safe) |
| 401, `the issuer may not sign with the token's algorithm` | Keycloak did not sign with RS256 | Set the access token signature algorithm of the client to RS256 |
| 503, and `could not fetch the signing keys` in the log | `PERMIT_MCP_JWKS_URL` is wrong or not reachable, or its certificate is not trusted | Open the URL from where the server runs |
| "Permit does not accept your sign-in", `the token exchange was answered with status 400` | The hostname is not pinned, the member has signed out, the exchange is off for the server's client, or the audience is not on the server's client | Read the reason in Keycloak's log |
| The same, `with status 403: access_denied` | The server's client is not in the audience of the token | Make its client id the URL of the MCP server |
| "Permit cannot be reached at the moment", `status 400: invalid_client` | The realm has no client with the id in `PERMIT_API_AUDIENCE` | Correct the setting, or add the client |
| The same, `status 401`: the client id or secret was not accepted | `PERMIT_MCP_CLIENT_ID` or the secret is wrong | [Get the secret](#the-secret-of-the-mcp-server) again |
| "Permit does not accept you as a member" | The Permit API answered 401. Mostly, the member never signed in to the dashboard, or signs in there with single sign-on (SSO), which is not supported | Have them sign in there once. If they did, without SSO, check `PERMIT_API_AUDIENCE`, and that the Permit API trusts this realm |
| The server does not start | A setting is missing or wrong, and the message names it | `must use https` means that an `http` URL goes to another machine: see [above](#settings-of-the-mcp-server) |
