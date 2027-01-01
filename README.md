# Permit MCP

> [!IMPORTANT]
> **2.0 is not released yet.** You build it from this branch. The current version is 1.x: its code,
> documentation and examples are on the
> [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1). 2.0 has
> [another purpose](docs/upgrading.md), so it does not replace every use of 1.x.

This is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server for
[Permit.io](https://permit.io), written in Go. With it, an AI agent such as Claude Code works with your
Permit workspace: it reads your policy, users and environments, asks who may do what, and changes
them after a plan that you can read first.

It speaks the versions 2026-07-28 and 2025-11-25 of the protocol. There are two ways to run it:

- `permit-mcp stdio` runs on your computer, for one MCP client, and acts with a Permit API key.
  Start here.
- `permit-mcp http` runs on a server, for all members of your workspace. Each signs in and acts as
  themselves. [Running the server](docs/operating.md) is for whoever sets it up, which is described
  for Permit on-prem only so far.

## Connect a client

### Build the command

You need Git and Go 1.27 or newer:

```sh
git clone https://github.com/permitio/permit-mcp
cd permit-mcp
go build -o bin/permit-mcp ./cmd/permit-mcp
bin/permit-mcp version
```

In the examples below, replace `/path/to` with the folder that you cloned into.

### Get an API key

Take the [API key of an environment](https://docs.permit.io/overview/use-the-permit-api-and-sdk#obtain-your-api-key)
from the Permit dashboard. The agent can do all that the key can, so begin with an environment for
development.

Do not put the key into a file that others get to see. Claude Code, Cursor and VS Code take it from
the environment variable `PERMIT_API_KEY`, so set that where they start. This asks for the key, so
that it does not get into the history of your shell:

```sh
printf 'Permit API key: ' && read -rs PERMIT_API_KEY && export PERMIT_API_KEY
```

Quit the client if it is running. Once you have added the server to it as below, go to the folder of
your project in the same shell, and start it there with `claude`, `cursor .` or `code .`. With
Permit on-prem, also put `PERMIT_API_URL` and `PERMIT_PDP_URL` into the `env` of the examples: the
[settings](docs/operating.md#settings) say what they are.

### Claude Code

Put this into `.mcp.json` in the folder of your project. It has only the name of the variable, so it
can be shared, but others need the path of their own command. See [its
documentation](https://code.claude.com/docs/en/mcp).

```json
{
  "mcpServers": {
    "permit": {
      "type": "stdio",
      "command": "/path/to/permit-mcp/bin/permit-mcp",
      "args": ["stdio"],
      "env": { "PERMIT_API_KEY": "${PERMIT_API_KEY}" }
    }
  }
}
```

### Claude Desktop

Open **Settings** > **Developer** > **Edit Config**, add this with your key in place of
`permit_key_FAKE`, and quit and start the app again. See
[its guide](https://modelcontextprotocol.io/docs/develop/connect-local-servers). This file,
`claude_desktop_config.json`, holds the key itself: do not share it or commit it.

```json
{
  "mcpServers": {
    "permit": {
      "command": "/path/to/permit-mcp/bin/permit-mcp",
      "args": ["stdio"],
      "env": { "PERMIT_API_KEY": "permit_key_FAKE" }
    }
  }
}
```

### Cursor

Put this into `~/.cursor/mcp.json`. See [its documentation](https://cursor.com/docs/context/mcp).

```json
{
  "mcpServers": {
    "permit": {
      "type": "stdio",
      "command": "/path/to/permit-mcp/bin/permit-mcp",
      "args": ["stdio"],
      "env": { "PERMIT_API_KEY": "${env:PERMIT_API_KEY}" }
    }
  }
}
```

### VS Code

Put this into `~/.copilot/mcp-config.json`. See
[its documentation](https://code.visualstudio.com/docs/agents/reference/mcp-configuration).

```json
{
  "mcpServers": {
    "permit": {
      "type": "stdio",
      "command": "/path/to/permit-mcp/bin/permit-mcp",
      "args": ["stdio"],
      "env": { "PERMIT_API_KEY": "${PERMIT_API_KEY}" },
      "tools": ["*"]
    }
  }
}
```

### Try it

Ask the agent "Which Permit environments can you reach?". It calls the tool `whoami`, which shows the
organization, projects and environments of the key.

- When the log of the client says `PERMIT_API_KEY is not set`, the client did not get the variable.
- When the server does not start for another reason, that log names the setting that is missing or
  wrong.
- When a tool answers that Permit does not accept the API key, the key is wrong, or the client passed
  on the name of the variable instead of its value.

### A server that someone runs for you

You need the URL of the server and, most times, the id of a client at your identity provider. Whoever
runs the server knows both. No API key is involved: the client opens your browser and you sign in.

- **Claude Code**: put the server into `.mcp.json` as below, and run `/mcp` to sign in.
- **Claude Desktop**: add the URL as a custom connector, under **Customize** > **Connectors**, as
  [its guide](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)
  says. Claude connects from the internet, so this works only when the server can be reached there.
- **Cursor** and **VS Code**: put the server into the same file as above.

Signing in for `permit:read` lets the agent read. For changes, whoever runs the server has to have
[turned them on](docs/operating.md#turning-on-changes). Then add [more
scopes](docs/operating.md#scopes) to `scopes` and sign in again. Claude Code takes one text, such as
`"permit:read permit:data:write"`, and Cursor a list. The documentation of VS Code names no setting
for them.

#### Claude Code, with sign-in

```json
{
  "mcpServers": {
    "permit": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "oauth": { "clientId": "mcp-client", "callbackPort": 8787, "scopes": "permit:read" }
    }
  }
}
```

#### Cursor, with sign-in

```json
{
  "mcpServers": {
    "permit": {
      "url": "https://mcp.example.com/mcp",
      "auth": { "CLIENT_ID": "mcp-client", "scopes": ["permit:read"] }
    }
  }
}
```

#### VS Code, with sign-in

```json
{
  "mcpServers": {
    "permit": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "oauthClientId": "mcp-client",
      "tools": ["*"]
    }
  }
}
```

## What an agent can do

- **Look around.** `whoami` shows what is within reach. `search_operations` finds operations of the
  Permit API by a few words, `describe_operation` shows what one takes, and `read` runs one that
  reads.
- **Ask Permit's own documentation.** `search_docs` finds pages of
  [docs.permit.io](https://docs.permit.io) by a few keywords, for how Permit works, how to use an SDK
  or what an error means, and `read_doc` shows one. They use a copy that is inside the server, and
  give the address of each page and the day of the copy.
- **Ask for decisions.** `check` and `check_bulk` say whether a user may do an action, `who_can` lists
  who may, and `what_can` what a user may do. They need write access to the environment, which the
  [API key of the environment](docs/operating.md#decisions) has.
- **Change something**, in two calls. `plan_change` shows what would change and some of what goes
  along with it, and changes nothing. Then `apply_data_change`, `apply_policy_change`,
  `apply_delete` or `apply_admin_change` applies that plan, once and within five minutes.

**The server asks you before a change that matters**, with a form that your client shows: a change
of the policy or of who has access, a delete, and a change of projects, environments, members and
policy guards. A client that cannot show the form can make no change that needs
[`permit:delete`](docs/operating.md#scopes), such as a delete, taking a role away or an update of a
role or a user, and none of the last kind, and [changes the rest without that
question](docs/security-model.md#who-is-asked-to-confirm). So have it ask you before it calls an
apply tool. On 2026-12-27, the documentation of Claude Code, Cursor and VS Code said that they show
such forms. That of Claude Desktop did not mention it. Over HTTP the server can ask only a client
that speaks the version 2026-07-28 of the protocol, and none through the Permit MCP Gateway.

After an error of an apply tool, do as it says and do not repeat the call: a new plan starts from what
is there now. An operation on many objects takes up to 50 of them in a call. [The security
model](docs/security-model.md) says what a plan guarantees, and what not.

## Read on

| Page | For |
| --- | --- |
| [Tool reference](docs/tools.md) | Every tool and every operation, the scope of each, and what no tool offers |
| [Running the server](docs/operating.md) | Whoever runs `permit-mcp http`: settings, scopes, changes, limits, logs, the container image |
| [Security model](docs/security-model.md) | Whoever has to approve the use of the server |
| [Coming from 1.x](docs/upgrading.md) | Who should stay on 1.x, and what is different |
| [Keycloak for Permit MCP](deploy/keycloak/README.md) | Permit on-prem |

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
```

Get gitleaks once, as the tests of the CI scripts run it. `test.sh` runs every test, with the race
detector and the coverage gate:

```sh
.github/scripts/fetch-tool.sh gitleaks
.github/scripts/test.sh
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
| `internal/docs` | The public documentation of Permit as Markdown, and the index that finds its pages by keywords |
| `internal/change` | Works out what a write changes: the state after it, and the difference |
| `internal/plan` | Signs the ids of planned changes, and checks them |
| `internal/audit` | The audit record and the trace of each call of a tool |
| `internal/limits` | Bounds how many calls a caller or an organization can make, in one replica or in all together |
| `internal/switches` | Reads the file with which whoever runs the server turns off changes and limits the organizations |
| `internal/valkey` | Keeps in Valkey what the replicas share: the counts of the limits, and the ids of used plans. A server that runs alone keeps those ids in memory |
| `internal/permitapi` | The only package that sends requests to the Permit API and the PDP. A session checks the member and the organization first |
| `internal/credentials` | The credential for a call to the Permit API: an API key, or a token that the identity provider gives in exchange for the caller's |
| `internal/credentials/httpcall` | Sends a request, bounds its answer, keeps the answer out of errors, and stops sending to a service that is down. In the trace of a call of a tool the request has a span |
| `internal/oauth` | Verifies the access token of a request, gives the tools the signed-in caller and its scopes, and writes the challenge for a missing scope |
| `internal/logging` | The loggers of the commands, which redact credentials, and `Secret`, the type that keeps one out of logs |
| `internal/tracing` | Starts the OpenTelemetry traces and sends them to a collector when there is one |
| `internal/standin` | Local servers that take the place of the Permit API and the PDP, for the tests and the evaluation |
| `internal/eval` | Measures how well a model works with the tools. [CONTRIBUTING.md](CONTRIBUTING.md) says how to run it |
| `docs` | The pages above, and the tests that check every Markdown page outside of `internal/docs/content`. `tools.md` is generated |
| `deploy/keycloak` | A Keycloak realm for Permit on-prem or local, and [how to set it up](deploy/keycloak/README.md) |
| `tools` | A Go module of its own for the checks: the commands in `cmd`, the tests of the CI scripts in `ci`, and the pinned versions of tools |
| `tools/conformance` | The pinned MCP conformance suite and the checks of it that may fail |
| `.github/scripts` | What the workflows run |

## Security

[SECURITY.md](SECURITY.md) says how to report a vulnerability.

## License

[MIT](LICENSE), but for `internal/docs/content/`: that is the text of the
[Permit docs](https://docs.permit.io), converted to Markdown, under the
[Apache License 2.0](internal/docs/content/LICENSE).
