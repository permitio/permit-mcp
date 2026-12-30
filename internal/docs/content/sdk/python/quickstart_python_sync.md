path: /sdk/python/quickstart_python_sync/
title: Check permissions with the Python SDK (sync)

# Check permissions with the Python SDK (sync)

Connect a Python application that doesn't use `asyncio` to Permit.io and call `permit.check()` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from synchronous Python code, for example a Flask app. At the end, a Flask app returns an allow or deny result for each request, and the check appears in the Permit audit log. If your code uses `asyncio`, see [Check permissions with the Python SDK (asyncio)](/sdk/python/quickstart-python/).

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

## 3. Install the sync Python SDK and check permissions

### Install and initialize the Python SDK (sync)

Install the `permit` package, import the sync `Permit` class, and create a `Permit` client that connects to your PDP. Use the sync SDK when your code doesn't use `asyncio`. The sync SDK and the asyncio SDK ship in the same `permit` package.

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

2. Import the `Permit` class from `permit.sync`. The `Permit` class in the top-level `permit` module is the asyncio version.

```python
from permit.sync import Permit
```

3. Create a `Permit` client. Replace `<YOUR_API_KEY>` with your environment API key, and set `pdp` to the URL of your PDP:

```python
# Connect the SDK to the PDP that evaluates permission checks.
permit = Permit(
    # in production, change this URL to the address of your PDP
    pdp="http://localhost:7766",
    # your environment API key
    token="<YOUR_API_KEY>",
)
```

| Option | Description |
| --- | --- |
| `token` | Your environment API key. |
| `pdp` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. |

In `permit` 3.1 or later, a request that runs past `pdp_timeout` or `api_timeout` raises `PermitConnectionError`, and a `pdp` that holds a user name or password makes every check raise `ValueError` before the SDK sends anything. See [Set the server URLs and timeouts](/sdk/python/usage-example/#server-urls-and-timeouts), and [Configure the Python SDK](/sdk/python/configuration/) for all settings.

To send checks to the managed Cloud PDP instead of a container PDP, set `pdp` to the Cloud PDP URL:

```python
permit = Permit(
    pdp="https://cloudpdp.api.permit.io",
    token="<YOUR_API_KEY>",
)
```

The Cloud PDP supports RBAC (role-based access control) and ReBAC (relationship-based access control) policies. ABAC (attribute-based access control) checks need a container PDP. See [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

### Check permissions with the Python SDK (sync)

Call `permit.check()` with three arguments. With the sync SDK, `permit.check()` returns `True` or `False` directly, so you call `permit.check()` without `await`. `permit.check()` returns `True` when the policy allows the action, and `False` otherwise.

| Argument | Description |
| --- | --- |
| `user` | The key that identifies the user in Permit, typically the user ID from your authentication provider. To pass attributes, use a dictionary with `key` and `attributes`. |
| `action` | The action key, for example `create`. |
| `resource` | The resource type key, for example `document`, or a dictionary with `type`, `tenant`, and `attributes`. |

This example checks whether the user `john@smith.com` can `create` a `document`:

```python
permitted = permit.check("john@smith.com", "create", "document")

if permitted:
    print("John is permitted to create a document")
else:
    print("John is NOT PERMITTED to create document!")
```

If `john@smith.com` exists in your environment and has a role that grants `create` on `document`, the example prints `John is permitted to create a document`. Otherwise, the example prints `John is NOT PERMITTED to create document!`. To add users and assign roles, see [Sync users](/how-to/sync-users/).

If the PDP can't be reached, `permit.check()` raises a `PermitConnectionError`, and the example ends without a decision. In your application, treat an error as a denied request, as in this function:

```python
from permit import PermitError
from permit.sync import Permit

def may_create(permit: Permit, user: str) -> bool:
    try:
        return permit.check(user, "create", "document")
    except PermitError as error:
        print(f"No decision: {type(error).__name__}")
        return False
```

#### Check a permission in a specific tenant

In a multi-tenant application, pass the tenant key in the `tenant` field of the resource dictionary. Take it from the record of the object, and not from the request of the user. A check without a tenant asks about the tenant `default`, so deny the request when a record has no tenant. To look up the keys of your tenants, call the [list tenants API](https://api.permit.io/v2/redoc#tag/Tenants/operation/list_tenants). In this example, replace `userId`, `action`, `resource`, and `tenant` with a user key, action key, resource key, and tenant key from your environment:

```python
permitted = permit.check("userId", "action", {"type": "resource", "tenant": "tenant"})
```

> **Note: Where checks run and where user data is stored**
>
> `permit.check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you create in the dashboard or sync through the Permit API are stored in the Permit control plane.

### Run a full Python example app (Flask)

This single-file Flask app syncs a user, creates a tenant, and assigns roles when the app starts. It runs a permission check on each request. The app is safe to restart: `permit.api.users.sync()` updates a user that already exists, and the app catches `PermitAlreadyExistsError` when the `tenant2` tenant already exists.

1. Create a directory for the project:

```bash
mkdir hello-permissions && cd hello-permissions
```

2. Optional: create a virtual environment for the project. The following command needs `pyenv` and `pyenv-virtualenv`.

```bash
pyenv virtualenv permissions && pyenv activate permissions
```

3. Install the Permit.io SDK and Flask:

```bash
pip install permit flask
```

4. Create a file called `test.py`:

```bash
touch test.py
```

5. Copy the following code into `test.py`. Replace `<YOUR_API_KEY>` with your environment API key.

   The first part of `test.py` creates the Flask app and the Permit client:

```python
import json

from permit.sync import Permit
from permit.exceptions import PermitAlreadyExistsError

from flask import Flask, Response

app = Flask(__name__)

# Connect the SDK to the PDP that evaluates permission checks.
permit = Permit(
    # in production, change this URL to the address of your PDP
    pdp="http://localhost:7766",
    # your environment API key
    token="<YOUR_API_KEY>",
)
```

Append `sync_objects()`, which creates the user, the `tenant2` tenant, and the two role assignments when the app starts:

```python
def sync_objects():
    # create the user, or update the user when the key already exists
    permit.api.users.sync({
        "key": "john@smith.com",
        "first_name": "John",
        "last_name": "Smith",
        "email": "john@smith.com",
    })
    permit.api.users.assign_role({"user": "john@smith.com", "role": "admin", "tenant": "default"})

    # create the tenant2 tenant. Creating a tenant that already exists raises
    # PermitAlreadyExistsError, so this app keeps the existing tenant and continues.
    try:
        permit.api.tenants.create({"key": "tenant2", "name": "Second Tenant"})
    except PermitAlreadyExistsError:
        pass
    permit.api.users.assign_role({"user": "john@smith.com", "role": "viewer", "tenant": "tenant2"})

sync_objects()
```

Append the `/` route handler, which checks the `default` tenant and answers `403` when the policy denies the action:

```python
@app.route("/")
def check_permissions():
    # permit.check() identifies the user by the key that sync_objects() synced to Permit.
    # A user key can be any string (an email, a database id) that is unique for each user.
    permitted = permit.check("john@smith.com", "retrieve", "task") # default tenant is used
    if not permitted:
        return Response(json.dumps({
            "result": "John Smith is NOT PERMITTED to retrieve task!"
        }), status=403, mimetype='application/json')

    return Response(json.dumps({
            "result": "John Smith is PERMITTED to retrieve task!"
        }), status=200, mimetype='application/json')
```

Append the `/tenant2` route handler, which sends the same kind of check to the `tenant2` tenant:

```python
@app.route("/tenant2")
def check_permissions_tenant2():
    # the resource dictionary sends the check to the tenant2 tenant instead of the default tenant
    permitted = permit.check("john@smith.com", "create", {"type": "task", "tenant": "tenant2"}) # tenant2 is used
    if not permitted:
        return Response(json.dumps({
            "result": "John Smith is NOT PERMITTED to create task (tenant 2)!"
        }), status=403, mimetype='application/json')

    return Response(json.dumps({
            "result": "John Smith is PERMITTED to create task (tenant 2)!"
        }), status=200, mimetype='application/json')
```

Create a `task` resource with `retrieve` and `create` actions. Grant `task:retrieve` to the `admin` role and leave `task:create` off the `viewer` role to see one allow and one denial. Both roles must exist before `sync_objects()` can assign them. To create them, see [Build an RBAC policy](/how-to/build-policies/rbac/building-rbac-policy/).

6. Start the app:

```bash
FLASK_APP=test flask run --host=0.0.0.0
```

7. Open the app URL that Flask prints (`http://127.0.0.1:5000` by default) in a browser, then open the `/tenant2` path.

The `/` route checks whether `john@smith.com` can `retrieve` a `task` in the `default` tenant. The `/tenant2` route checks whether `john@smith.com` can `create` a `task` in the `tenant2` tenant. Each route returns HTTP `200` with a JSON `result` message that contains `is PERMITTED`, or HTTP `403` with a message that contains `is NOT PERMITTED`. Once the PDP has the role assignments, `/tenant2` returns HTTP `403` if no other grant allows `create`. With `task:retrieve` granted to `admin` in the `default` tenant, `/` returns the following result.

```json
{ "result": "John Smith is PERMITTED to retrieve task!" }
```

If a route returns `is NOT PERMITTED` and you expect an allow, check in the Permit dashboard that the role of `john@smith.com` in that tenant grants the action on the `task` resource.

If the container PDP can't be reached, or runs with another API key than the app, `permit.check()` raises a `PermitConnectionError`, and the route returns HTTP `500` with `Internal Server Error`. The terminal shows the reason. For an app that reads the user from the login, protects several routes, and answers `503` without a PDP, see [Use the Python SDK with FastAPI, Django, and Flask](/sdk/python/web-frameworks/#flask).

### Check ABAC permissions with the Python SDK (sync)

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass the user and the resource as dictionaries that carry the attributes the policy compares. In this example, replace `check@permit.io`, `action`, `resource`, and `tenant` with a user key, action key, resource key, and tenant key from your environment:

```python
permitted = permit.check(
    # the user, with just-in-time attributes that user set conditions evaluate
    {
        "key": "check@permit.io",
        "attributes": {
            "location": "England",
            "department": "Engineering",
        },
    },
    # the action
    "action",
    # the resource, with just-in-time attributes that resource set conditions evaluate
    {
        "type": "resource",
        "attributes": {
            "hasApproval": "true",
        },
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
