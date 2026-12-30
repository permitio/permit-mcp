path: /ai-security/access-request-mcp/food-ordering-demo-example/
title: Food ordering demo: human approval for an AI agent

# Food ordering demo: human approval for an AI agent

Run a family food ordering assistant in which an AI agent requests access and one-time approvals through the Permit.io Access Request Model Context Protocol (MCP) server, and a parent approves or denies each request. This tutorial is for AI agent builders who want a working human-in-the-loop (HITL) agent, from the Permit policy to a running chat client.

In this tutorial, you:

- Run the app, and send, approve, and use both kinds of request.
- Read how the app models restaurants, roles, and approval flows with relationship-based access control (ReBAC) and Permit Elements.
- Read how the app adds food ordering tools to the Access Request MCP server, and how the server learns which user signed in.
- Read how a FastAPI backend serves the agent to several family members, in a web page and in a terminal.

To learn the concepts first, read the [Access Request MCP overview](/ai-security/access-request-mcp/overview/). To add the server to an agent you already have, see [Add the Access Request MCP server to your agent](/ai-security/access-request-mcp/implementation-guide/).

## What you build

The demo is a family food ordering system:

- **Children** can list the restaurants, and see the dishes of the restaurants allowed for children.
- When a child wants to open a **restricted restaurant**, the agent sends an access request.
- When a child wants a **dish that costs more than $10**, the agent sends an operation approval request.
- **Parents** review the requests and approve or deny them.
- After a parent approves, the child can open the restaurant, or order one dish that costs more than $10.

### Components

| Component | Role in the demo |
| --- | --- |
| **Model** | Reads the user's message and decides which tool to call, such as `order_dish`. The model is Gemini, a model served by Ollama, or a scripted stand-in that needs no API key. |
| **Permit.io with ReBAC** | Stores the restaurant roles and the policy, and holds the requests. |
| **Policy decision point (PDP)** | Answers the permission checks. Docker Compose runs the PDP as a container next to the app. |
| **MCP server** | Exposes Permit access requests, operation approvals, and resource instances as MCP tools, plus the demo's food ordering tools. |
| **FastAPI backend** | Signs family members in, starts an MCP server for each chat, filters the tools by role, and runs the agent. |
| **Web page and CLI client** | Two ways for a family member to sign in and chat with the agent. |

The code is the [ai-access-request-mcp example](https://github.com/permitio/examples/tree/main/ai-access-request-mcp) in permitio/examples. The example installs version 1 of the Access Request MCP server, the [`permit-mcp` package](https://pypi.org/project/permit-mcp/) on PyPI. The source of the package is on the [`release/v1` branch](https://github.com/permitio/permit-mcp/tree/release/v1) of permitio/permit-mcp.

## Prerequisites

- Docker with Compose.
- A Permit.io account and an environment API key. See [Get your API key](/overview/get-api-key/). The setup writes its policy to that environment, so use an environment made for this demo.
- Optional: a Gemini API key from [Google AI Studio](https://aistudio.google.com/app/apikey), or [Ollama](https://ollama.com) with a model that supports tool calling. Without either, the app uses the scripted stand-in, which understands the prompts on this page.

## Set up the project

### 1. Clone the example

Clone the permitio/examples repository, and change to the example's directory:

```bash
git clone https://github.com/permitio/examples
cd examples/ai-access-request-mcp
```

### 2. Create the `.env` file

Copy the example file:

```bash
cp .env.example .env
```

Then set these variables in `.env`:

| Variable | Value |
| --- | --- |
| `PERMIT_API_KEY` | Your environment API key. |
| `GEMINI_API_KEY` | Optional. Your Gemini API key. When the variable is set, Gemini picks the tools. |
| `MODEL_PROVIDER` | Optional. `gemini`, `ollama`, or `scripted`. When the variable is empty, the app uses Gemini if `GEMINI_API_KEY` is set, and the scripted stand-in if not. |

The other variables have defaults that work with Docker Compose.

> **Warning: Keep the `.env` file out of version control**
>
> The `.env` file holds your environment API key. Anyone with that key can change the environment's policy through the Permit API. The example's `.gitignore` excludes the file.

## Run the app and review requests

### 1. Start the app

```bash
docker compose up -d --build --wait
```

Docker Compose starts three services in order:

1. `pdp`, the PDP, connected to your Permit environment.
2. `setup`, which writes the policy, the Permit Elements, and the demo data to your environment, waits until the PDP answers as the policy says, and exits.
3. `app`, the backend and its web page, on `http://localhost:8000`.

To see what the setup did, read its log:

```bash
docker compose logs setup
```

The log ends with `The PDP has the policy`.

### 2. Open the chat

Open `http://localhost:8000` in two browser windows, one of them private, so that a child and a parent can be signed in at the same time.

To chat in a terminal instead, run the command-line client in each of two terminals:

```bash
docker compose exec -it app python client.py
```

### 3. Sign in as a demo user

Sign in as `rose` in one window and as `joe` in the other. The password of each user is the username followed by `_password`, for example `rose_password`.

| User | Role | Restaurants the user can open |
| --- | --- | --- |
| `joe`, `jane` | Parent | All |
| `henry`, `rose` | Child | Pizza Palace and Burger Bonanza |

The web page lists the tools that the agent can call for the signed-in user. A child's agent has five tools. A parent's agent has all of them, including the tools that approve and deny requests.

### 4. Request access to a restricted restaurant

As `rose`, send these messages one at a time:

1. `Show me the dishes at Sushi World`. The `list_dishes` tool refuses, because `rose` has no role on that restaurant.
2. `Request access to Sushi World because I love sushi`. The agent calls `create_access_request` with the `child-can-view` role.

### 5. Approve the access request as a parent

As `joe`, send these messages one at a time:

1. `Show the access requests for Sushi World`. The agent lists the request from `rose`.
2. `Approve rose's access request for Sushi World`. Permit assigns `child-can-view` on Sushi World to `rose`.

A few seconds later, send `Show me the dishes at Sushi World` as `rose` again. The PDP has the role assignment, and `list_dishes` returns the dishes:

(Image: Chat of the child user rose: list_dishes at Sushi World is refused, rose sends an access request, and list_dishes then returns the dishes)

### 6. Request approval for an expensive dish

As `rose`, send these messages one at a time:

1. `Order the Deluxe Burger from Burger Bonanza`. The dish costs $12.99, so the `order_dish` tool refuses.
2. `Request approval for the Deluxe Burger at Burger Bonanza because I cleaned my room`. The agent calls `create_operation_approval`.

### 7. Approve the dish and confirm the one-time approval

As `joe`, send these messages one at a time:

1. `Show the dish approval requests`. The agent lists the request from `rose`.
2. `Approve rose's dish request`. Permit assigns the `_Approved_` role on Burger Bonanza to `rose`.

As `rose`, order the Deluxe Burger again after a few seconds. The order goes through. Order the dish once more, and `order_dish` refuses, because an approval covers one order:

(Image: Chat of the child user rose: the first Deluxe Burger order is refused, rose requests approval, the next order is placed, and the order after that is refused)

Each permission check in these steps appears in the Permit [audit log](/how-to/use-audit-logs/types-and-filtering/).

To stop the app, run:

```bash
docker compose down
```

To run the app without Docker for development, see [Run it in dev mode](https://github.com/permitio/examples/tree/main/ai-access-request-mcp#run-it-in-dev-mode) in the example's README.

## Model the permissions in Permit

The `setup` service runs [`scripts/setup_permit.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/scripts/setup_permit.py), which calls the Permit API to create everything in this section. The script updates what already exists, so you can run it again.

### 1. Create a ReBAC resource for restaurants

The `restaurants` resource has two roles for the family. The roles are resource roles: a user has them on one restaurant, not on all restaurants.

**scripts/setup_permit.py**

```python
def role_upserts(schema: str) -> list[Upsert]:
    """The resource roles: parents may do anything, children only read."""
    roles = {
        PARENT_ROLE: ("Parent", ["create", "read", "update", "delete"]),
        CHILD_ROLE: ("Child can view", ["read"]),
    }
    path = f"{schema}/resources/{RESOURCE}/roles"
    return [
        Upsert(
            path,
            f"{path}/{key}",
            {"key": key, "name": name, "permissions": permissions},
            {"name": name, "permissions": permissions},
        )
        for key, (name, permissions) in roles.items()
    ]
```

`PARENT_ROLE` is `parent`, and `CHILD_ROLE` is `child-can-view`. A child can see a restaurant's dishes only with the `child-can-view` role on that restaurant.

### 2. Create the Permit Elements

[Permit Elements](/embeddable-uis/overview/) are embeddable UI components for access request and approval flows. The Access Request MCP server uses the same flows through the Permit API. The setup creates three elements:

| Element | Type | What it does in the demo |
| --- | --- | --- |
| `restaurant-requests` | [User Management](/embeddable-uis/element/user-management/) | Stores access requests: a child asks for `child-can-view` on a restaurant. |
| `dish-approval` | [Operation Approval](/embeddable-uis/element/operation-approval/) | Adds the `_Reviewer_` and `_Approved_` roles to the `restaurants` resource. |
| `dish-requests` | [Approval Management](/embeddable-uis/element/approval-management/) | Stores operation approvals: a child asks to order one dish. |

(Image: Permit dashboard Elements screen with the Dish approval element and the Dish requests element)

In the `restaurant-requests` element, the permission levels decide who manages requests and which role a user can request:

**scripts/setup_permit.py**

```python
# Parents manage the requests; children can be given `child-can-view`.
"roles_to_levels": {"LEVEL_1": [PARENT_ROLE], "LEVEL_4": [CHILD_ROLE]},
```

With the roles that `dish-approval` adds, the `restaurants` resource has four roles:

| Role | Permissions on `restaurants` |
| --- | --- |
| `parent` | `create`, `read`, `update`, `delete` |
| `child-can-view` | `read` |
| `_Reviewer_` | `review`, `approve`, `deny` |
| `_Approved_` | `operate` |

(Image: Policy Editor in the Permit dashboard with the actions of the Restaurants resource against the roles child-can-view, Approved, Reviewer, and parent)

### 3. Add test users and resource instances

The setup creates a resource instance for each restaurant and a user for each family member. Then the setup assigns the roles: parents get `parent` and `_Reviewer_` on every restaurant, and children get `child-can-view` on the restaurants allowed for children.

**scripts/setup_permit.py**

```python
def role_assignments(tenant: str) -> list[dict[str, str]]:
    """Parents are `parent` and `_Reviewer_` everywhere; children `child-can-view` where allowed."""
    assignments = []
    for member in FAMILY:
        for restaurant in RESTAURANTS:
            if member.role == "parent":
                roles = [PARENT_ROLE, REVIEWER_ROLE]
            elif restaurant.allowed_for_children:
                roles = [CHILD_ROLE]
            else:
                roles = []
            assignments += [
                {
                    "user": member.username,
                    "role": role,
                    "tenant": tenant,
                    "resource_instance": f"{RESOURCE}:{restaurant.key}",
                }
                for role in roles
            ]
    return assignments
```

## Configure the Access Request MCP server

The Access Request MCP server reads its settings from environment variables. The backend starts one server for each chat, and builds the server's environment in [`app/mcp_session.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/mcp_session.py):

**app/mcp_session.py**

```python
env = {
    "PERMIT_API_KEY": settings.permit_api_key.get_secret_value(),
    "PERMIT_API_URL": settings.permit_api_url,
    "PERMIT_PDP_URL": settings.permit_pdp_url,
    "PERMIT_TENANT": settings.tenant,
    "PERMIT_RESOURCE": RESOURCE,
    "PERMIT_ACCESS_REQUEST_ELEMENT": ACCESS_ELEMENT,
    "PERMIT_OPERATION_APPROVAL_ELEMENT": APPROVAL_MANAGEMENT_ELEMENT,
    "PERMIT_MCP_USER": username,
    "DB_PATH": str(settings.db_path.resolve()),
}
```

`PERMIT_MCP_USER` is the user that every tool acts as. No tool takes a user as a parameter. The app sets the user from the verified sign-in token, so the model never chooses whom a tool acts for.

The model's API key and the secret that signs the tokens aren't in the server's environment. For every variable, see the [environment variable reference](/ai-security/access-request-mcp/implementation-guide/#required-variables).

## Add food ordering tools to the MCP server

[`app/food_ordering_mcp.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/food_ordering_mcp.py) creates the Access Request MCP server and adds two tools to it: `list_dishes` and `order_dish`. The code in steps 1 to 4 is the body of the file's `build_server` function.

### 1. Create the custom server file

`create_server` from the `permit_mcp` package returns an MCP server with the access request, operation approval, resource, and permission tools. The two food ordering tools use the same user as those tools, from `settings.user`:

**app/food_ordering_mcp.py**

```python
user_id = settings.user
if user_id is None:
    raise ConfigError("Set PERMIT_MCP_USER to the key of the signed-in user.")
mcp = create_server(settings)

async def permitted(action: str, instance: str) -> bool:
    try:
        return await permit.check(user_id, action, instance)
    except (PermitError, TimeoutError) as error:
        # The model sees the text of a ToolError only, not that of any other exception.
        raise ToolError("Permit did not answer, so nothing was done. Try again.") from error
```

`permitted` asks the PDP whether the user can perform an action on a restaurant. When Permit doesn't answer, `permitted` raises an error, so the tool lists or orders nothing.

### 2. Add the list_dishes tool

`list_dishes` returns dishes only when the user has the `read` permission on the restaurant. The model reads the error text, tells the user that access is denied, and offers to send an access request:

**app/food_ordering_mcp.py**

```python
@mcp.tool()
async def list_dishes(restaurant_id: str) -> list[dict[str, str | float]]:
    """Lists the dishes of a restaurant and their prices in dollars.

    The dishes are listed only when the user may read the restaurant; otherwise the user
    needs to send an access request first.

    Args:
        restaurant_id: The key of the restaurant, from list_resource_instances.
    """
    if not await permitted("read", f"{RESOURCE}:{restaurant_id}"):
        raise ToolError(
            "Access denied. You are not permitted to view dishes from this restaurant."
        )
    return [
        {"name": name, "price": price} for name, price in db.list_dishes(db_path, restaurant_id)
    ]
```

### 3. Look up the dish and the user in order_dish

`order_dish` checks the `read` permission first, and then looks up the dish's price and the user's family role in the app's database:

**app/food_ordering_mcp.py**

```python
@mcp.tool()
async def order_dish(restaurant_id: str, dish_name: str) -> str:
    """Orders a dish from a restaurant.

    A child may order a dish that costs more than $10 only with an approved operation
    approval, which covers one order.

    Args:
        restaurant_id: The key of the restaurant, from list_resource_instances.
        dish_name: The name of the dish.
    """
    instance = f"{RESOURCE}:{restaurant_id}"
    if not await permitted("read", instance):
        raise ToolError("Access denied. You are not permitted to order from this restaurant.")
    dish = db.find_dish(db_path, restaurant_id, dish_name)
    if dish is None:
        raise ToolError(f"There is no dish called '{dish_name}' at this restaurant.")
    name, price = dish
    user = db.get_user(db_path, user_id)
    if user is None:
        raise ToolError(f"There is no user '{user_id}'.")
```

### 4. Check the permissions in order_dish

When a child orders a dish that costs more than $10, `order_dish` checks the `operate` permission, which only the `_Approved_` role grants. Before the order goes through, the tool removes the role, so each approval covers one order:

**app/food_ordering_mcp.py**

```python
if user.role == "child" and price > MAX_CHILD_PRICE:
    if not await permitted("operate", instance):
        raise ToolError(
            f"{name} costs ${price:.2f}, and you can only order dishes up to "
            f"${MAX_CHILD_PRICE:.2f}. To order it, request an approval."
        )
    # One approval, one order. The PDP can still allow `operate` for a few seconds after
    # the approval was used; the API knows it is gone.
    try:
        await permit.api.users.unassign_role(
            RoleAssignmentRemove(
                user=user_id,
                role=APPROVED_ROLE,
                resource_instance=instance,
                tenant=settings.tenant,
            )
        )
    except PermitNotFoundError as error:
        raise ToolError(
            f"Your approval for {name} was already used for an earlier order. "
            "To order it again, request a new approval."
        ) from error
return f"Order placed: {name} (${price:.2f})."
```

A role change takes a few seconds to reach the PDP. If the child orders again in those seconds, the PDP can still allow `operate`. The Permit API then reports that the role is gone, and `order_dish` refuses the order.

### 5. Run the custom server

The file's entry point reads the settings from the environment and serves the tools over standard input and output (stdio):

**app/food_ordering_mcp.py**

```python
def create_permit(settings: Settings) -> Permit:
    """The Permit client for the environment and the PDP in the settings."""
    return Permit(
        pdp=settings.pdp_url,
        token=settings.api_key,
        api_url=settings.api_url,
        pdp_timeout=PDP_TIMEOUT_SECONDS,
    )


def main() -> None:
    """Serves the tools over stdio."""
    settings = Settings.from_env()
    build_server(create_permit(settings), get_settings().db_path, settings).run(transport="stdio")


if __name__ == "__main__":
    main()
```

You don't run this file yourself. The backend starts the server for each chat.

## Serve the agent with FastAPI and a CLI

The backend connects the signed-in user, the model, and the MCP server.

### Find the backend files

| File | What it does |
| --- | --- |
| [`app/main.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/main.py) | The FastAPI app: the `/token` sign-in endpoint, the `/ws/chat` WebSocket endpoint, and the web page. |
| [`app/auth.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/auth.py) | Password hashing, and creating and verifying the sign-in tokens. |
| [`app/mcp_session.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/mcp_session.py) | Starts the MCP server for a chat and connects to it. |
| [`app/agent.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/agent.py) | The agent loop: the model picks tools, and the agent runs them. |
| [`app/models.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/app/models.py) | The Gemini and Ollama adapters. |
| [`client.py`](https://github.com/permitio/examples/blob/main/ai-access-request-mcp/client.py) | The command-line chat client. |

### Build the FastAPI backend

#### 1. Add the sign-in endpoint

`POST /token` checks the username and password, and returns a signed token that names the user:

**app/main.py**

```python
@app.post("/token")
async def sign_in(
    form: Annotated[OAuth2PasswordRequestForm, Depends()],
    runtime: Annotated[Runtime, Depends(get_runtime)],
) -> dict[str, str]:
    """Checks the username and password, and returns a token for the chat."""
    user = db.get_user(runtime.settings.db_path, form.username)
    if user is None or not verify_password(form.password, user.hashed_password):
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="Incorrect username or password",
            headers={"WWW-Authenticate": "Bearer"},
        )
    token = create_token(user.username, runtime.token_secret, runtime.settings.token_minutes)
    return {
        "access_token": token,
        "token_type": "bearer",
        "username": user.username,
        "role": user.role,
    }
```

#### 2. Authenticate the WebSocket connection

The first message of a chat carries the token. `read_token` verifies the token's signature and expiry, and returns the username:

**app/main.py**

```python
async def authenticate(websocket: WebSocket, runtime: Runtime) -> db.User | None:
    """Reads the first message, `{"token": ...}`, and returns its user."""
    try:
        first = await asyncio.wait_for(websocket.receive_json(), AUTH_TIMEOUT_SECONDS)
    except (TimeoutError, ValueError, WebSocketDisconnect):
        return None
    token = first.get("token") if isinstance(first, dict) else None
    username = read_token(token, runtime.token_secret) if isinstance(token, str) else None
    return db.get_user(runtime.settings.db_path, username) if username else None
```

#### 3. Start the MCP server and filter the tools by role

The chat endpoint closes a connection without a valid token. For a signed-in user, the endpoint starts an MCP server that acts as that user, and creates an agent with the server's tools:

**app/main.py**

```python
user = await authenticate(websocket, runtime)
if user is None:
    await websocket.close(code=status.WS_1008_POLICY_VIOLATION, reason="Not authenticated")
    return
async with runtime.sessions(user.username) as session:
    # Caught inside the session, which would wrap it in an ExceptionGroup.
    try:
        tools = (await session.list_tools()).tools
        agent = Agent(runtime.model, session, tools, user.username, user.role)
```

`runtime.sessions` starts the server with the environment from Configure the Access Request MCP server. The agent keeps only the tools that the user's role needs:

**app/agent.py**

```python
def allowed_tools(role: Role, tools: Sequence[types.Tool]) -> list[types.Tool]:
    """The MCP tools a family member with this role may use."""
    if role == "parent":
        return list(tools)
    return [tool for tool in tools if tool.name in CHILD_TOOLS]
```

`CHILD_TOOLS` holds `list_resource_instances`, `create_access_request`, `create_operation_approval`, `list_dishes`, and `order_dish`. The filter keeps the model's choice of tools small. Permit still decides what the user can do in each call.

#### 4. Run the tool calls that the model asks for

For each message, the agent sends the conversation and the tools to the model, runs the tool calls that the model asks for, and returns the results to the model. The loop ends when the model replies with text only:

**app/agent.py**

```python
async def send(self, text: str, emit: Emit) -> None:
    """Answers one message: lets the model call tools until it replies with text only."""
    self.history.append(Message("user", text))
    for _ in range(MAX_STEPS):
        reply = await self._model.reply(self.history, self._specs, self._system)
        self.history.append(Message("assistant", reply.text, reply.tool_calls, raw=reply.raw))
        if reply.text:
            await emit({"type": "text", "content": reply.text})
        if not reply.tool_calls:
            return
        results = [await self._run(call, emit) for call in reply.tool_calls]
        self.history.append(Message("tool", results=results))
    await emit({"type": "error", "content": f"Stopped after {MAX_STEPS} rounds of tool calls."})
```

`emit` sends each reply and tool result to the browser or the CLI client over the WebSocket.

### Build the CLI chat client

The client uses the same two endpoints as the web page. It gets a token from `/token`, sends the token as the first WebSocket message, and then sends what the user types:

**client.py**

```python
async def chat(token: str) -> None:
    """Reads messages until `exit`, and prints what the agent does for each."""
    url = APP_URL.replace("http", "ws", 1) + "/ws/chat"
    async with websockets.connect(url) as socket:
        await socket.send(json.dumps({"token": token}))
        ready = json.loads(await socket.recv())
        print(f"Signed in as {ready['username']} ({ready['role']}), model: {ready['model']}")
        print("Type 'exit' to quit.\n")
        while True:
            message = (await asyncio.to_thread(input, "You: ")).strip()
            if message.lower() == "exit":
                return
            if not message:
                continue
            await socket.send(json.dumps({"message": message}))
            while True:
                event = json.loads(await socket.recv())
                if event["type"] == "done":
                    break
                show(event)
```

The client never sends a username after sign-in. The backend takes the user from the token.

## Next steps

- [Add the Access Request MCP server to your agent](/ai-security/access-request-mcp/implementation-guide/): configure and run the server with your own resource and elements, and see every tool.
- [Access Request MCP overview](/ai-security/access-request-mcp/overview/): learn when an agent needs human approval.
- [Permit Elements](/embeddable-uis/overview/): embed the request and approval screens in your own application.
- [Permit MCP Gateway](/permit-mcp-gateway/): authorize every MCP tool call without changing your MCP servers.
- Questions: join the [Permit.io Slack community](https://io.permit.io/slack).

Next step

Rolling out agents across your org? [Book a security review →](https://www.permit.io/demo)
