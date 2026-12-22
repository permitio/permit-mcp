# Family food ordering

A parent and a child can use the same chat app with different permissions. Each signs in
from a terminal. Gemini proposes tool calls, and the backend runs them through an in-process
Permit MCP server. Orders are simulated. No money or food changes hands.

- A child can read menus at restaurants where they have the `child-can-view` role. A parent
  can approve or deny a request to see another menu.
- A child needs a separate, one-time approval for a dish over $10. The approval applies to
  the **restaurant**, so it can cover any one qualifying dish there.
- A parent can review requests from a second chat while the child's chat stays open.

> [!IMPORTANT]
> Use localhost and a disposable Permit environment. The passwords below are public. The
> seed command writes users, roles and restaurants to that environment. Interactive chat
> sends messages and tool results to Gemini. Use synthetic data.

## Try the complete flow offline

From this directory, use Python 3.11 or later and [uv](https://docs.astral.sh/uv/) 0.13.4
or later. The example uses this checkout of `permit-mcp` and the repository's lockfile.

```shell
uv sync --locked
uv run --locked --offline pytest -q tests/test_cli.py
```

After dependency installation, this test needs no keys, dashboard setup or external
services. It signs in through the terminal client, opens a real WebSocket to Uvicorn on
loopback, recovers from a simulated model error and orders a cheese pizza. It checks the
user on the permission request and the order sent back to the model.

## How the signed-in user reaches the tools

```mermaid
flowchart TD
    accTitle: Family food ordering
    accDescr: The backend verifies the family member. Both sets of MCP tools recheck the session.
    CLI["Terminal chat"] -->|"Sign in and open WebSocket"| App["FastAPI backend"]
    App <-->|"Messages and suggested tool calls"| Gemini["Gemini"]
    App -->|"Propose approval or denial"| Parent["Parent"]
    Parent -->|"Confirm exact decision and ID"| App
    subgraph session["One in-process MCP server per chat"]
        Who["Identity resolver"] --> Permit["PermitTools"]
        Who --> Food["Menu and order tools"]
    end
    App -->|"Verified JWT subject"| session
    Who -->|"Check account and role"| DB[("SQLite")]
    Food -->|"Read prices"| DB
    Food --> SDK["Permit Python SDK"]
    Permit -->|"Requests and reviews"| API["Permit API"]
    Permit -->|"Check permission"| PDP["Policy decision point"]
    SDK -->|"Consume an approval"| API
    SDK -->|"Check read and operate"| PDP
    classDef local fill:#e3edff,stroke:#3462a3,color:#132c4e
    classDef service fill:#e0f7ec,stroke:#237552,color:#0d402b
    classDef identity fill:#fff0d5,stroke:#9a5b09,color:#573507
    class CLI,App,DB,Permit,Food,SDK local
    class API,PDP,Gemini service
    class Who,Parent identity
```

1. `food-ordering-chat` posts the username and password to `/token`. FastAPI checks the bcrypt
   hash in SQLite and issues a 30-minute JWT. Its subject is the username, which doubles as
   the Permit user key. The server signs tokens with `FOOD_ORDERING_JWT_SECRET`.
2. The client sends the bearer token in the `Authorization` header when it opens `/ws/chat`.
   FastAPI verifies the signature, expiry and account before accepting the connection.
   An expired session closes with code 1008. Sign in again to continue.
3. [The session](./src/food_ordering/session.py) gives both sets of tools the same identity
   resolver. On every call it confirms the account and role still match the session. A
   removed account or a changed role prevents further calls, including reviews.
4. [The chat](./src/food_ordering/chat.py) gives Gemini the session's tool schemas. Neither the
   system prompt nor a tool argument sets the caller. The chat requires a restaurant on
   every new request and only allows access requests for the `child-can-view` role.

`list_resource_instances` uses the environment key to list restaurants in the configured
tenant, including restaurants whose menus the user cannot read. Both `list_dishes` and
`order_dish` check `read` as the signed-in user before looking up a dish.

### How an order uses an approval

```mermaid
sequenceDiagram
    participant Child as Child's chat
    participant Tool as order_dish
    participant PDP as Permit PDP
    participant API as Permit API
    Child->>Tool: Order a dish over $10
    Tool->>PDP: Check read, then operate
    alt Permission denied
        Tool-->>Child: Request menu access or approval
    else Both allowed
        Tool->>API: Remove the child's _Approved_ role here
        alt Removed
            Tool-->>Child: Order confirmed
        else Missing role or API error
            Tool-->>Child: Order refused
        end
    end
```

The policy decision point can briefly allow `operate` after a role changes. The
[order tool](./src/food_ordering/tools.py) therefore waits for the SDK to remove the
approval. A missing assignment stops the order even when the policy check still passes.

## Set up Permit

### The resource and its roles

In the Permit dashboard, go to Policy, Resources, and create a resource `restaurants` with two
ReBAC roles, `parent` and `child-can-view`.

![The restaurants resource](./assets/create-resource.png)

In the Policy Editor, give `parent` create, read, update and delete, and `child-can-view` read.

![The policy of the two roles](./assets/policy.png)

### The elements

Create a User Management element for the access requests:

- Name: Restaurant requests
- Configure elements based on: ReBAC Resource Roles
- Resource type: restaurants
- Role permission levels: level 1 (Workspace Owner) `parent`; assignable roles
  `child-can-view`

![The User Management element](./assets/user-management.png)

Its Get Code dialog shows its key, `restaurant-requests`: the value of
`PERMIT_ACCESS_REQUEST_ELEMENT`.

![The element's key](./assets/user-code.png)

Create an Operation Approval element named "Dish approval" on the `restaurants` resource. It
adds two roles to the resource, `_Approved_` and `_Reviewer_`, and an `operate` action.

![The Operation Approval element](./assets/approval-element.png)

Then, in the Policy Editor, check that `restaurants#_Approved_` has the `operate` permission,
and grant it if not. `order_dish` asks the PDP for `operate` before it orders a dish above
$10.00 for a child, so without it every such order is refused, approved or not.

Create an Approval Management element named "Dish requests". Its key, `dish-requests`, is the
value of `PERMIT_OPERATION_APPROVAL_ELEMENT`.

![The Approval Management element](./assets/approval-management.png)

## Set up the app

For an interactive session, get a [Gemini API key](https://aistudio.google.com/app/apikey)
and an API key from the disposable Permit environment you configured above.

```shell
git clone --branch release/v1 https://github.com/permitio/permit-mcp
cd permit-mcp/examples/food-ordering-system
uv sync --locked
cp .env.example .env    # then fill it in
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `PERMIT_MCP_MODE` | `standard` | The only mode the server and seed command accept. |
| `PERMIT_API_KEY` | required | An environment-level Permit API key. |
| `PERMIT_RESOURCE` | required | `restaurants`. The app's own tools and the seed use it too. |
| `PERMIT_ACCESS_REQUEST_ELEMENT` | required here | `restaurant-requests`, the User Management element. |
| `PERMIT_OPERATION_APPROVAL_ELEMENT` | required here | `dish-requests`, the Approval Management element. |
| `PERMIT_TENANT` | `default` | The tenant of the restaurants and users. |
| `PERMIT_API_URL` | `https://api.permit.io` | Base URL for Permit API calls. |
| `PERMIT_PDP_URL` | `https://cloudpdp.api.permit.io` | The PDP that answers permission checks. The cloud PDP evaluates ReBAC policies. |
| `FOOD_ORDERING_JWT_SECRET` | required | The key that signs and verifies sign-in tokens, at least 32 bytes, such as the output of `openssl rand -hex 32`. There is no default: the server does not start without it. |
| `FOOD_ORDERING_DB` | `food_ordering.db` | The SQLite database. |
| `GEMINI_API_KEY` | required | The Gemini API key. |
| `GEMINI_MODEL` | `gemini-3.8-flash` | Set this to a model available to your Gemini project. |

Leave `PERMIT_DISCOVERY_API_KEY` unset. The server and seed command reject both `discovery`
and `mixed` because discovery tools use the server's credentials. Each family session binds
the signed-in user and ignores `PERMIT_MCP_USER`. See the
[repository README](../../README.md#configuration) for all Permit settings.

Then create the database and the matching objects in Permit:

```shell
uv run --locked --env-file .env food-ordering-seed
```

It creates the four restaurants as `restaurants` instances, with their names and whether
children may see them as attributes, and the four family members as users. Parents get
`parent` and `_Reviewer_` on every restaurant; children get `child-can-view` on Pizza Palace
and Burger Bonanza, the two restaurants open to children. Run again, it updates the
attributes of the restaurants that exist to match the database, and assigns only the roles
that are missing.

## Run it

Start the backend on `http://127.0.0.1:8000`.

```shell
uv run --locked --env-file .env food-ordering-server
```

It exits with status 2 and names the variable when the configuration is incomplete.

In another terminal in this directory, start the chat and sign in.

```shell
uv run --locked food-ordering-chat
```

| Username | Password | Role |
| --- | --- | --- |
| `joe` | `joe_password` | parent |
| `jane` | `jane_password` | parent |
| `henry` | `henry_password` | child |
| `rose` | `rose_password` | child |

Try, as henry: "What can I eat at Pizza Palace?", "I want a pepperoni pizza", then, after
a parent approved the request, the same order again. Ask for Sushi World's menu to file an
access request. As joe, try "Show me the pending requests" and then "Approve it".

Before approving or denying, check the tool name, request ID and any reviewer comment in
the chat. Copy the entire confirmation line, including its one-time code, into your next
message. Any other reply discards the proposal. The server sends the confirmed decision
directly to the tool. The model cannot confirm its own proposal.

## The tools

| Tool | Parents | Children |
| --- | --- | --- |
| `list_resource_instances` | yes | yes |
| `check_permission` | yes | no |
| `create_access_request`, `create_operation_approval` | yes | yes |
| `get_*`, `list_*`, `approve_*`, `deny_*`, `cancel_*` of both kinds | yes | no |
| `list_dishes`, `order_dish` | yes | yes |

Permit decides what each user may do: a child's server leaves the reviewer tools out so that
the model does not offer them, and Permit refuses a review from someone without the reviewer
role either way.

## Tests

The suite restricts sockets to loopback and local Unix sockets. It uses temporary SQLite
databases and HTTP stand-ins for the Permit API, the policy decision point and Gemini.
Run all the example checks from this directory after `uv sync --locked`.

```shell
uv run --locked --offline pytest -q
uv run --locked --offline mypy
uv run --locked --offline ruff check .
uv run --locked --offline ruff format --check .
```

The tests inspect requests for each tool, including calls with a model-supplied identity.
They also exercise token expiry, account and role changes, repeated orders after an approval
has been consumed and safe handling of provider errors.
