# Family Food Ordering System

> [!NOTE]
> This example has moved to [`ai-access-request-mcp`](https://github.com/permitio/examples/tree/main/ai-access-request-mcp) in permitio/examples, which runs it
> with Docker Compose, a web chat and the CLI. The copy here stays for the tutorials that link
> its files.

The Family Food-Ordering CLI is a simple command-line interface that lets authenticated family members browse restaurants, place orders, and manage access.
It is powered by a Permit-based MCP server and an LLM backend.

## How it works
The system allows parents and children to order dishes from various restaurants, with some restrictions.
Children can only access certain restaurants or dishes if they’ve been granted permission.

- To access restricted restaurants, children must submit an access request.
- For certain dishes, children must request one-time approval before they can order.

## Prerequisites

- Python >= 3.11
- `uv` >= 0.13.4 (older releases trust a compromised eMudhra root when downloading packages, GHSA-hq85-5cpj-mr62)
- Running instance of the [Local Permit PDP](https://docs.permit.io/how-to/deploy/deploy-to-production/#installing-the-pdp)

## Setting up Permit

Let's start by defining the resource for which we wish to create and manage access requests, along with its access control policies and Elements.

Permit Elements is a set of prebuilt and embeddable UI components that provide fully functional access control. It enables us to quickly set up access requests and operation approval flows in our system.

There are four types of Permit Elements: two for access request flows and the other two for operation approval.

- **Access Request Element**: Enable users to request access to restricted resources.
- **User Management Element**: To control which users are eligible to manage access requests submitted by others, based on their permission levels, and to approve or deny requests.
- **Operation Approval Element**: Enable users to request approval for a specific action on a resource.
- **Approval Management Element**: To manage operational approval requests.

In addition to being used as UI components, Permit Elements can also be interacted with via the Permit API, which is used to build the Permit MCP Server.

### Access Control Design

For our food ordering system, we'll define:

- A resource with the key `restaurants`
- Two roles, one for parents and the other for children who have access to a restaurant.
    - `parent`: Can create, read, update, and delete dishes in a restaurant.
    - `child-can-view`: Can only read dishes.
- A user management element called "Restaurant requests" to enable parents to manage requests sent by children to access a restricted restaurant.
- An operation approval element called "Dish approval" will add two extra roles to the restaurant resource (`Reviewer` and `Approved`). These roles will determine who can review an approval request and whose request has been approved.
- An approval management element called "Dish requests".

### Create a Resource

In your Permit dashboard, navigate to Policy > Resources, then click on the **Create a Resource** button. Name the resource `restaurants` and add these two ReBAC roles: `parent` and `child-can-view`.

![image info](./assets/create-resource.png)

In the **Policy Editor** tab, give the added ReBAC roles the following permissions:

![image info](./assets/policy.png)

### Create User Management Element
Navigate to elements in the sidebar and create a user management element with the following values:

  - Name: Restaurant requests
  - Configure elements based on: ReBAC Resource Roles
  - Resource Type: restaurants
  - Role permission levels:
    - Level 1 - Workspace Owner: parent
    - Assignable Roles: child-can-view

![image info](./assets/user-management.png)

Click **Create**. Then click on **Get Code** in the new user management tab. You will see the element config ID `restaurant-requests`. Take note of it, as we will use it later.

![image info](./assets/user-code.png)

### Create Operation Approval Element

Create an operation approval element with the following values:
- Name: Dish approval
- Resource Type: `restaurants`

![approval-element](./assets/approval-element.png)

### Create Approval Management

Create an approval management element called "Dish Requests".

![Approval management](./assets/approval-management.png)

Get the element config ID "dish-requests" and take note of it, as we will use it later on.

## Run the local demo

Use a disposable Permit environment. First startup creates resource instances, users
and role assignments in that environment. The chat sends prompts and tool results to Gemini.
Run the demo on localhost only.

From the repository root, prepare the shared workspace and configure the example.

```sh
uv sync --locked --all-packages
cd examples/food-ordering-system
cp .env.example .env
```

Set the Permit values in the example's `.env` using the resource and elements above.
Set `GEMINI_API_KEY`, choose a Gemini model that supports tool calls in `GEMINI_MODEL`,
and choose a local `DEMO_PASSWORD` of 1 to 72 bytes. The four local users share that
password when the database is first created. Changing the variable leaves existing rows
unchanged. The server creates a new signing key on each start, so sign in again after restarting.

```sh
uv run --locked uvicorn server:app --host 127.0.0.1
```

Run `uv run --locked client.py` in a second terminal in this directory. Sign in as
`joe` or `jane` for a parent, or `henry` or `rose` for a child. Type `exit` to quit.
