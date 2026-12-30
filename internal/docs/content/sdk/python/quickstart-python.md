path: /sdk/python/quickstart-python/
title: Check permissions with the Python SDK (asyncio)

# Check permissions with the Python SDK (asyncio)

Connect a Python application that uses `asyncio` to Permit.io and call `permit.check()` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from Python code. At the end, a FastAPI app returns an allow or deny result for each request, and the check appears in the Permit audit log. If your code doesn't use `asyncio`, see [Check permissions with the Python SDK (sync)](/sdk/python/quickstart_python_sync/).

## Prerequisites

- A Permit.io account with at least one policy. If you don't have a policy yet, complete the [Quickstart](/quickstart/).
- Docker, if you run the policy decision point (PDP) as a container. See [Install Docker](https://docs.docker.com/get-docker/).

The samples on this page use example keys, such as the resource `document`. Use a policy with these keys, or replace them with the keys of your policy. The policy of the [Quickstart](/quickstart/) has the user `sam@permit.io`, the role `Admin`, the resource `Document`, and the action `publish`. The PDP compares keys exactly, so with that policy, a check on `document` is denied.

## 1. Get your environment API key

The SDK and the PDP authenticate with Permit using an environment API key. Each API key belongs to one environment.

1. In the [Permit dashboard](https://app.permit.io/), open the **Projects** screen.
2. Find the [project](/overview/glossary/#projects) and the [environment](/overview/glossary/#environment) you want to connect to.
3. On the environment card, click the (Image: Three dots menu icon) icon in the top-right corner.
4. Click **Copy API Key**.

(Image: Projects screen with the environment card menu open and Copy API Key highlighted)

> **Note: Copy the API key from the user menu**
>
> You can also copy the API key of the active environment from **User Menu > Copy Environment Key**.
>
> (Image: User menu open with Copy Environment Key highlighted)

> **Info: The user menu copies the active environment's key**
>
> The API key you copy from the user menu belongs to the active environment in the sidebar. If you switch the active environment and click **Copy Environment Key** again, you copy a **different** API key: the key of the newly active environment.

> **Warning: Keep the API key out of source control**
>
> Anyone with your environment API key can change that environment's policy and data through the Permit API. Load the API key from an environment variable or a secret store, and don't commit the API key to your repository.

## 2. Set up your policy decision point (PDP)

Your application sends each permission check to a [policy decision point (PDP)](/overview/how-does-it-work/#the-policy-decision-point-pdp), the service that evaluates the check against your policy. Use the managed Cloud PDP that Permit.io runs, or run the PDP as a Docker container on your machine.

The SDK examples on this page connect to a container PDP at `http://localhost:7766`. To use the Cloud PDP, set the SDK's PDP URL to `https://cloudpdp.api.permit.io` instead.

**Cloud PDP**

The Cloud PDP needs no installation. When you create your client in step 3, set the PDP URL to `https://cloudpdp.api.permit.io`. For example, the Node.js SDK reads the key from the `PERMIT_API_KEY` environment variable.

```js
import { Permit } from "permitio";

const permit = new Permit({ pdp: "https://cloudpdp.api.permit.io" });
```

> **Note: Cloud PDP policy models**
>
> The Cloud PDP is a managed service that Permit.io runs. The Cloud PDP supports RBAC (role-based access control) and ReBAC (relationship-based access control) policies. The Cloud PDP does not support ABAC (attribute-based access control) policies, so the ABAC examples on this page need a container PDP.
>
> For capabilities, limits, and when to choose each PDP type, see [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

**Container PDP**

Pull and run the `permitio/pdp-v2` container image. Docker must be installed and running.

### 1. Pull the PDP container from Docker Hub

```bash
docker pull permitio/pdp-v2:latest
```

### 2. Run the PDP container

Load your environment API key into `PDP_API_KEY` in your shell. Docker passes the variable to the container.

```bash
docker run -it -p 7766:7000 --env PDP_DEBUG=True --env PDP_API_KEY permitio/pdp-v2:latest
```

| Option | Meaning |
| --- | --- |
| `-p 7766:7000` | Maps port `7766` on your machine to port `7000` inside the container. The SDK sends checks to `http://localhost:7766`. |
| `PDP_API_KEY` | The environment API key. The PDP uses the API key to load that environment's policy and data from Permit. |
| `PDP_DEBUG=True` | Turns on debug logging in the container output. |

To confirm the PDP container is running, run `docker ps` in a second terminal. The output lists a container from the `permitio/pdp-v2:latest` image with `0.0.0.0:7766->7000/tcp` in the `PORTS` column.

For more PDP options, see [Run the PDP](/overview/run-pdp/).

## 3. Install the Python SDK and check permissions

### Install and initialize the Python SDK (asyncio)

Install the `permit` package, import the `Permit` class, and create a `Permit` client that connects to your PDP. The `Permit` class in the `permit` module uses `asyncio`. If your code doesn't use `asyncio`, use the sync Python SDK instead.

1. Install the Permit.io Python SDK. These examples use [`permit` 4.0.1](https://pypi.org/project/permit/4.0.1/), which requires Python 3.11 or later and pydantic 2.10 or later (2.12 or later on Python 3.14).

```bash
pip install permit
```

If you install `permit` without specifying a version, pip can select an older release to satisfy your Python version or dependency constraints.

- On an older Python, pip installs the newest release that supports that Python: 3.0.1 on Python 3.10, 2.8.3 on Python 3.9, and 2.8.2 on Python 3.8.
- When your project pins pydantic 1, or a pydantic release below 2.10 (below 2.12 on Python 3.14), pip installs an older release, such as 3.2.x for a pydantic 1 pin. `permit` 4.0 doesn't run on pydantic 1.
- When your project pins one of these packages below the version that `permit` 4.0 requires, pip installs an older release: `aiohttp>=3.14.5`, `multidict>=7.2.1`, `loguru>=0.8.0`, `typing-extensions>=4.16.0`, `yarl>=1.25.1`, `dnspython>=2.9.2`, or `idna>=3.21`. A cap that allows no `multidict` 7 release, such as `multidict<7`, has the same effect, and gets 3.1.0.

To get the 4.0 series, raise the pin, as V2 and V3 in the [Python SDK migration guide](https://github.com/permitio/permit-python/blob/v4.0.0/MIGRATION.md#v2-pydantic-210-or-later) describe. Without a pin, installing `permit` 4.0 upgrades the packages in your environment that are older than these minimums, pydantic 1 included. pydantic 2 is a major release: if your own code has pydantic 1 models, V2 says how to keep them working on pydantic 2.

To upgrade an application from `permit` 3.x, see [Upgrade the Python SDK from version 3 to 4](/sdk/python/upgrade-from-v3/), or [Upgrading from permit 3.x to 4.0.0](https://github.com/permitio/permit-python/blob/v4.0.0/MIGRATION.md#upgrading-from-permit-3x-to-400) in the migration guide, which lists each breaking change in 4.0 and what to change. From a 2.x release, follow its [Upgrading from permit 2.x to 3.0.0](https://github.com/permitio/permit-python/blob/v4.0.0/MIGRATION.md#upgrading-from-permit-2x-to-300) section first. `permit` 3.2.x gets security fixes until 2027-12-13. To stay on 3.x until you upgrade, require `permit>=3.2.1,<4`.

2. Import the `Permit` class:

```python
from permit import Permit
```

3. Create a `Permit` client. Replace `<YOUR_API_KEY>` with your environment API key, and set `pdp` to the URL of your PDP:

```python
# Connect the SDK to the PDP that evaluates permission checks.
permit = Permit(
    # your environment API key
    token="<YOUR_API_KEY>",

    # in production, change this URL to the address of your PDP
    pdp="http://localhost:7766",

    # optional, the timeout in seconds for requests to the PDP (supported from version 2.5.0)
    pdp_timeout=5,
    # optional, the timeout in seconds for requests to the Permit API (supported from version 2.5.0)
    api_timeout=5,
)
```

| Option | Description |
| --- | --- |
| `token` | Your environment API key. |
| `pdp` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. |
| `pdp_timeout` | Optional. Timeout in seconds for requests to the PDP. Available since SDK version 2.5.0. |
| `api_timeout` | Optional. Timeout in seconds for requests to the Permit API. Available since SDK version 2.5.0. |

In `permit` 3.1 or later, a request that runs past `pdp_timeout` or `api_timeout` raises `PermitConnectionError`, and a `pdp` that holds a user name or password makes every check raise `ValueError` before the SDK sends anything. See [Set the server URLs and timeouts](/sdk/python/usage-example/#server-urls-and-timeouts), and [Configure the Python SDK](/sdk/python/configuration/) for all settings.

To send checks to the managed Cloud PDP instead of a container PDP, set `pdp` to the Cloud PDP URL:

```python
permit = Permit(
    token="<YOUR_API_KEY>",
    pdp="https://cloudpdp.api.permit.io",
)
```

The Cloud PDP supports RBAC (role-based access control) and ReBAC (relationship-based access control) policies. ABAC (attribute-based access control) checks need a container PDP. See [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

### Check permissions with the Python SDK (asyncio)

Call `await permit.check()` inside an `async` function, with three arguments. `permit.check()` returns `True` when the policy allows the action, and `False` otherwise.

| Argument | Description |
| --- | --- |
| `user` | The key that identifies the user in Permit, typically the user ID from your authentication provider. To pass attributes, use a dictionary with `key` and `attributes`. |
| `action` | The action key, for example `create`. |
| `resource` | The resource type key, for example `document`, or a dictionary with `type`, `tenant`, and `attributes`. |

This example checks whether the user `john@smith.com` can `create` a `document`:

```python
import asyncio

from permit import Permit

async def main():
    # permit 3.1 or later
    async with Permit(token="<YOUR_API_KEY>", pdp="http://localhost:7766") as permit:
        permitted = await permit.check("john@smith.com", "create", "document")

    if permitted:
        print("John is permitted to create a document")
    else:
        print("John is NOT PERMITTED to create document!")

asyncio.run(main())
```

The `async with` block closes the client's connections when the check ends, and needs `permit` 3.1 or later. With `permit` 3.0, create the client with `permit = Permit(...)` and leave out `async with`.

If `john@smith.com` exists in your environment and has a role that grants `create` on `document`, the example prints `John is permitted to create a document`. Otherwise, the example prints `John is NOT PERMITTED to create document!`. To add users and assign roles, see [Sync users](/how-to/sync-users/).

If the PDP can't be reached, `permit.check()` raises a `PermitConnectionError`, and the example ends without a decision. In your application, treat an error as a denied request, as in this function:

```python
from permit import Permit, PermitError

async def may_create(permit: Permit, user: str) -> bool:
    try:
        return await permit.check(user, "create", "document")
    except PermitError as error:
        print(f"No decision: {type(error).__name__}")
        return False
```

> **Warning: Await every check**
>
> `permit.check()` without `await` returns a coroutine, and `if permit.check(...)` is true for every user. Test each route with a user who is denied. See [Find a check without await](/sdk/python/testing/#unawaited).

#### Check a permission in a specific tenant

In a multi-tenant application, pass the tenant key in the `tenant` field of the resource dictionary. Take it from the record of the object, and not from the request of the user. A check without a tenant asks about the tenant `default`, so deny the request when a record has no tenant. To look up the keys of your tenants, call the [list tenants API](https://api.permit.io/v2/redoc#tag/Tenants/operation/list_tenants).

This example checks whether `john@permit.io` can `read` documents in the `awesome_inc` tenant. Like every `await permit.check()` call, it runs inside an `async` function:

```python
permitted = await permit.check(
    # the key of the user
    "john@permit.io",
    # the action
    "read",
    # the resource (all resources of type document under the awesome_inc tenant)
    { "type": "document", "tenant": "awesome_inc" }
)
```

> **Note: Where checks run and where user data is stored**
>
> `permit.check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you create in the dashboard or sync through the Permit API are stored in the Permit control plane.

### Run a full Python example app (FastAPI)

This single-file FastAPI app runs a permission check on each request to its root URL.

1. Create a directory for the project:

```bash
mkdir hello-permissions && cd hello-permissions
```

2. Optional: create a virtual environment for the project. The following command needs `pyenv` and `pyenv-virtualenv`.

```bash
pyenv virtualenv permissions && pyenv activate permissions
```

3. Install the Permit.io SDK, FastAPI, and Uvicorn, the server that runs the app:

```bash
pip install permit fastapi "uvicorn[standard]"
```

4. Create a file called `test.py`:

```bash
touch test.py
```

5. Copy the following code into `test.py`. Replace `<YOUR_API_KEY>` with your environment API key, and `john@smith.com` with the key of a user in your environment.

   The first part of `test.py` creates the FastAPI app, the Permit client, and the user the app checks:

```python
from permit import Permit
from fastapi import FastAPI, status, HTTPException
from fastapi.responses import JSONResponse

app = FastAPI()

# Connect the SDK to the PDP that evaluates permission checks.
permit = Permit(
    # in production, change this URL to the address of your PDP
    pdp="http://localhost:7766",
    # your environment API key
    token="<YOUR_API_KEY>",
)

# The user must exist in your environment and have a role that grants the action.
# To create users and assign roles, see the Sync users guide.
user = {
    "key": "john@smith.com",
    "first_name": "John",
    "last_name": "Smith",
    "email": "john@smith.com",
} # in a real app, you would typically decode the user id from a JWT token
```

Append the route handler, which runs one check per request to `/` and answers `403` when the policy denies the action:

```python
@app.get("/")
async def check_permissions():
    permitted = await permit.check(user["key"], "read", "document")
    if not permitted:
        raise HTTPException(status_code=status.HTTP_403_FORBIDDEN, detail={
            "result": f"{user.get('first_name')} {user.get('last_name')} is NOT PERMITTED to read document!"
        })

    return JSONResponse(status_code=status.HTTP_200_OK, content={
        "result": f"{user.get('first_name')} {user.get('last_name')} is PERMITTED to read document!"
    })
```

6. Start the app. Replace `<YOUR_LOCALHOST_PORT_NUMBER>` with a free port, for example `8000`:

```bash
uvicorn test:app --reload --port=<YOUR_LOCALHOST_PORT_NUMBER>
```

7. Open `http://localhost:<YOUR_LOCALHOST_PORT_NUMBER>` in a browser.

The app checks whether `john@smith.com` can `read` a `document`. If the policy allows the action, the app returns HTTP `200` with this body:

```json
{ "result": "John Smith is PERMITTED to read document!" }
```

Otherwise, the app returns HTTP `403` with the message `John Smith is NOT PERMITTED to read document!`. If the app returns `is NOT PERMITTED` and you expect an allow, check that `john@smith.com` has a role that grants `read` on `document`, in the environment of your API key.

If the container PDP can't be reached, or runs with another API key than the app, `permit.check()` raises a `PermitConnectionError`, and the app returns HTTP `500` with `Internal Server Error`. The terminal shows the reason. For an app that reads the user from the login, protects several routes, and answers `503` without a PDP, see [Use the Python SDK with FastAPI, Django, and Flask](/sdk/python/web-frameworks/#fastapi).

### Explore the Python example repository

The [python-quickstart example](https://github.com/permitio/examples/tree/main/python-quickstart) in the permitio/examples repository contains a FastAPI app that uses SQLAlchemy, PostgreSQL, and the Permit.io Python SDK. The example covers:

- RBAC (role-based access control) policy
- ABAC policy
- ReBAC (relationship-based access control) policy
- Terraform setup

It runs with `docker compose up --build`, which starts a local PDP next to the app and needs only your environment API key. The folder's README has the run steps.

(Image: Swagger UI of the Python quickstart example: auth routes to sign up and sign in, design routes to list, create, read, edit and delete designs, and comment routes, each protected route marked with a lock)

Signed in as `reader@example.com`, `POST /designs` returns 403, because the reader role has no `create` permission on `design`:

(Image: Swagger UI, POST /designs as reader@example.com: 403 Forbidden with the detail Permit denied reader@example.com the action create on this design)

Signed in as `creator@example.com`, the same request returns 201:

(Image: Swagger UI, POST /designs as creator@example.com: 201 with the new design Onboarding, its creator_email set to creator@example.com)

### Check ABAC permissions with the Python SDK (asyncio)

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass the user and the resource as dictionaries that carry the attributes the policy compares. In this example, replace `check@permit.io`, `action`, `resource`, and `tenant` with a user key, action key, resource key, and tenant key from your environment:

```python
permitted = await permit.check(
    # the user object
    {
        # the user key
        "key": "check@permit.io",
        # just-in-time attributes on the user
        "attributes": {
            "location": "England",
            "department": "Engineering",
        },
    },
    # the action the user is trying to do
    "action",
    # the resource the user is trying to act on
    {
        # the type of the resource (the resource key)
        "type": "resource",
        # just-in-time attributes on the resource
        "attributes": {
            "hasApproval": "true",
        },
        # the tenant the resource belong to
        "tenant": "tenant",
    }
)
```

For checks on one resource instance, checks of many resources, and lists of permissions, see [Check permissions with the Python SDK](/sdk/python/permission-checks/). For the same calls in other languages, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with the Python SDK](/sdk/python/permission-checks/) with tenants, attributes, and resource instances, and filter lists.
- [Use the Python SDK with FastAPI, Django, and Flask](/sdk/python/web-frameworks/) to protect the routes of your application.
- [Python SDK examples](/sdk/python/usage-example/) for the common calls, with a list of all Python guides.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
