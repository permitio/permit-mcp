path: /sdk/python/bulk-operations/
title: Bulk operations with the Python SDK

# Bulk operations with the Python SDK

The bulk methods of the Python SDK create, replace, or delete many objects in one request to the Permit.io API. This reference is for Python developers who sync application data into Permit, for example during a first import.

The examples assume an initialized client named `permit`, as set up in [Create a client](/sdk/python/configuration/#create-a-client). Run the asyncio examples inside an `async` function.

## Bulk methods

| Method of `permit.api` | Effect | Returns |
| --- | --- | --- |
| `users.bulk_create()` | Creates users. | Nothing to read |
| `users.bulk_replace()` | Creates users, or updates those that exist. | Nothing to read |
| `users.bulk_delete()` | Deletes users by key or ID. | Nothing to read |
| `tenants.bulk_create()` | Creates tenants. | Nothing to read |
| `tenants.bulk_delete()` | Deletes tenants with all their data. | Nothing to read |
| `resource_instances.bulk_replace()` | Creates resource instances, or replaces their attributes. | Nothing to read |
| `resource_instances.bulk_delete()` | Deletes resource instances. | Nothing to read |
| `role_assignments.bulk_assign()` | Assigns roles. | A report with `assignments_created` |
| `role_assignments.bulk_unassign()` | Removes role assignments. | A report with `assignments_removed` |
| `relationship_tuples.bulk_create()` | Creates relationship tuples. | Nothing to read |
| `relationship_tuples.bulk_delete()` | Deletes relationship tuples. | Nothing to read |
| `roles.bulk_replace()` | Creates or replaces roles. | A result with `created` and `updated` |

Each method takes one list. An entry is a dictionary with the fields of the object, or a model from `permit.api.models`, such as `UserCreate`. The `bulk_delete()` methods for users, tenants, and resource instances take a list of texts.

The SDK sends all the entries of a call in one request and doesn't split them. The Permit API rejects the whole request when it holds more entries than [the bulk limits](/how-to/bulk-operations/#bulk-limits) allow. Bulk calls count toward the [API rate limits](/api/api-with-cli/#rate-limiting).

## Split a large set into several calls

This function cuts any number of entries into slices and sends one request for each slice. Set `size` to a number within [the bulk limits](/how-to/bulk-operations/#bulk-limits):

**asyncio**

```python
from collections.abc import Iterable
from itertools import islice


async def replace_users(users: Iterable[dict], size: int) -> None:
    entries = iter(users)
    while part := list(islice(entries, size)):
        await permit.api.users.bulk_replace(part)
        print(f"Replaced {len(part)} users")


people = ({"key": f"user-{number}@permit.io"} for number in range(1, 26))
await replace_users(people, size=10)
```

**Sync**

```python
from collections.abc import Iterable
from itertools import islice


def replace_users(users: Iterable[dict], size: int) -> None:
    entries = iter(users)
    while part := list(islice(entries, size)):
        permit.api.users.bulk_replace(part)
        print(f"Replaced {len(part)} users")


people = ({"key": f"user-{number}@permit.io"} for number in range(1, 26))
replace_users(people, size=10)
```

For 25 users, the code prints:

```text
Replaced 10 users
Replaced 10 users
Replaced 5 users
```

- **Memory.** The function also takes a generator, for example one that reads a database cursor, so the program doesn't need to hold every record.
- **A failure in the middle.** The slices before the failed one are stored. `bulk_replace()` is safe to repeat, so run the whole import again.
- **Time.** A large slice takes longer. If your client has an `api_timeout` and a call reaches it, use smaller slices. See [Timeouts](/sdk/python/configuration/#timeouts).
- **One slice after the other.** Don't start all slices at once with `asyncio.gather()`. They count toward the rate limits, and entries of the same user in two slices can then arrive in any order.

## Bulk users

An entry has the fields of [`users.create()`](/sdk/python/user/create/): `key`, and optionally `email`, `first_name`, `last_name`, `attributes`, and `role_assignments`.

`users.bulk_create()` creates users that don't exist. When one of them exists, the call raises a `PermitAlreadyExistsError` and creates none:

**asyncio**

```python
from permit import PermitAlreadyExistsError

users = [
    {"key": "kim@permit.io", "role_assignments": [{"role": "editor", "tenant": "acme-corp"}]},
    {"key": "jane@permit.io"},
]
try:
    await permit.api.users.bulk_create(users)
    print("Created two users")
except PermitAlreadyExistsError:
    print("One of the users exists already, so none was created")
```

**Sync**

```python
from permit import PermitAlreadyExistsError

users = [
    {"key": "kim@permit.io", "role_assignments": [{"role": "editor", "tenant": "acme-corp"}]},
    {"key": "jane@permit.io"},
]
try:
    permit.api.users.bulk_create(users)
    print("Created two users")
except PermitAlreadyExistsError:
    print("One of the users exists already, so none was created")
```

In an environment that has the user `jane@permit.io`, the code prints:

```text
One of the users exists already, so none was created
```

`users.bulk_replace()` creates the users that the environment doesn't have, and updates the others. Despite its name, the method doesn't clear what an entry leaves out: a stored user keeps those fields, and keeps all roles. An entry with `role_assignments` adds roles and removes none. Each key can occur once in the list:

**asyncio**

```python
await permit.api.users.bulk_replace(
    [
        {"key": "kim@permit.io", "first_name": "Kim"},
        {"key": "jane@permit.io", "attributes": {"department": "finance"}},
    ]
)

jane = await permit.api.users.get("jane@permit.io")
print(jane.email, jane.attributes, [role.role for role in jane.roles])
```

**Sync**

```python
permit.api.users.bulk_replace(
    [
        {"key": "kim@permit.io", "first_name": "Kim"},
        {"key": "jane@permit.io", "attributes": {"department": "finance"}},
    ]
)

jane = permit.api.users.get("jane@permit.io")
print(jane.email, jane.attributes, [role.role for role in jane.roles])
```

Jane keeps the email and the role:

```text
jane@permit.io {'department': 'finance'} ['viewer']
```

The role assignments inside the entries have [a limit of their own](/how-to/bulk-operations/#bulk-limits), so a call can be refused although it has few enough users.

`users.bulk_delete()` takes keys or IDs, and skips a user that doesn't exist. A mistyped key therefore raises no error, and its user keeps the access. Look at the users that are left:

**asyncio**

```python
await permit.api.users.bulk_delete(["john@permit.io", "nobody@permit.io"])

print([user.key for user in (await permit.api.users.list()).data])
```

**Sync**

```python
permit.api.users.bulk_delete(["john@permit.io", "nobody@permit.io"])

print([user.key for user in (permit.api.users.list()).data])
```

```text
['jane@permit.io']
```

To sync one user, for example at login, use [`users.sync()`](/sdk/python/user/sync/).

## Bulk tenants

`tenants.bulk_create()` creates all the tenants or none. `key` and `name` are required, and `description` and `attributes` are optional. The call raises a `PermitAlreadyExistsError` when one of the tenants exists:

**asyncio**

```python
await permit.api.tenants.bulk_create(
    [
        {"key": "initech", "name": "Initech", "attributes": {"tier": "gold"}},
        {"key": "umbrella", "name": "Umbrella"},
    ]
)
print([tenant.key for tenant in await permit.api.tenants.list()])
```

**Sync**

```python
permit.api.tenants.bulk_create(
    [
        {"key": "initech", "name": "Initech", "attributes": {"tier": "gold"}},
        {"key": "umbrella", "name": "Umbrella"},
    ]
)
print([tenant.key for tenant in permit.api.tenants.list()])
```

```text
['default', 'acme-corp', 'globex', 'initech', 'umbrella']
```

`tenants.bulk_delete()` takes keys or IDs. When one of them names no tenant, the call raises a `PermitNotFoundError` and deletes none.

> **Danger: Deleting a tenant deletes its data**
>
> `tenants.bulk_delete()` also deletes the resource instances, role assignments, and relationship tuples of each tenant. The Python SDK has no method that restores them.

**asyncio**

```python
from permit import PermitNotFoundError

try:
    await permit.api.tenants.bulk_delete(["globex", "no-such-tenant"])
except PermitNotFoundError:
    print("One of the tenants doesn't exist, so none was deleted")
```

**Sync**

```python
from permit import PermitNotFoundError

try:
    permit.api.tenants.bulk_delete(["globex", "no-such-tenant"])
except PermitNotFoundError:
    print("One of the tenants doesn't exist, so none was deleted")
```

```text
One of the tenants doesn't exist, so none was deleted
```

## Bulk resource instances

`resource_instances.bulk_replace()` creates each instance that the environment doesn't have. `key`, `resource`, and `tenant` are required. For an instance that exists, the call replaces all of its attributes, so name every attribute that the instance keeps. An instance never moves to another tenant:

**asyncio**

```python
await permit.api.resource_instances.bulk_replace(
    [
        {"key": "budget", "resource": "document", "tenant": "acme-corp"},
        {
            "key": "roadmap",
            "resource": "document",
            "tenant": "acme-corp",
            "attributes": {"classification": "internal"},
        },
    ]
)
roadmap = await permit.api.resource_instances.get("document:roadmap")
print(roadmap.attributes)
```

**Sync**

```python
permit.api.resource_instances.bulk_replace(
    [
        {"key": "budget", "resource": "document", "tenant": "acme-corp"},
        {
            "key": "roadmap",
            "resource": "document",
            "tenant": "acme-corp",
            "attributes": {"classification": "internal"},
        },
    ]
)
roadmap = permit.api.resource_instances.get("document:roadmap")
print(roadmap.attributes)
```

```text
{'classification': 'internal'}
```

`resource_instances.bulk_delete()` names each instance as `<resource>:<key>`. IDs don't work in this call. It skips an instance that doesn't exist, and raises a `PermitNotFoundError` when the resource type doesn't exist:

**asyncio**

```python
await permit.api.resource_instances.bulk_delete(["document:report-7", "document:budget"])

found = await permit.api.resource_instances.list(resource_key="document")
print([instance.key for instance in found])
```

**Sync**

```python
permit.api.resource_instances.bulk_delete(["document:report-7", "document:budget"])

found = permit.api.resource_instances.list(resource_key="document")
print([instance.key for instance in found])
```

```text
['report-8']
```

## Bulk role assignments

`role_assignments.bulk_assign()` assigns roles in a tenant or on a resource instance. The user, the role, and the tenant must exist. The report has the number of assignments that are new:

**asyncio**

```python
report = await permit.api.role_assignments.bulk_assign(
    [
        {"user": "john@permit.io", "role": "admin", "tenant": "acme-corp"},
        {"user": "jane@permit.io", "role": "editor", "resource_instance": "document:report-7"},
    ]
)
print("New role assignments:", report.assignments_created)
```

**Sync**

```python
report = permit.api.role_assignments.bulk_assign(
    [
        {"user": "john@permit.io", "role": "admin", "tenant": "acme-corp"},
        {"user": "jane@permit.io", "role": "editor", "resource_instance": "document:report-7"},
    ]
)
print("New role assignments:", report.assignments_created)
```

When neither user has the role yet, the code prints:

```text
New role assignments: 2
```

An assignment that exists already isn't an error and doesn't count as new.

`role_assignments.bulk_unassign()` removes roles. `user`, `role`, and `tenant` are required, and `resource_instance` is needed for a role on one object:

**asyncio**

```python
report = await permit.api.role_assignments.bulk_unassign(
    [
        {"user": "john@permit.io", "role": "editor", "tenant": "acme-corp"},
        {"user": "jane@permit.io", "role": "admin", "tenant": "acme-corp"},
    ]
)
print("Removed role assignments:", report.assignments_removed)
```

**Sync**

```python
report = permit.api.role_assignments.bulk_unassign(
    [
        {"user": "john@permit.io", "role": "editor", "tenant": "acme-corp"},
        {"user": "jane@permit.io", "role": "admin", "tenant": "acme-corp"},
    ]
)
print("Removed role assignments:", report.assignments_removed)
```

John has the first role, and Jane doesn't have the second one:

```text
Removed role assignments: 1
```

The call skips an assignment that doesn't exist, so a mistyped user, role, or tenant raises no error. Compare `assignments_removed` with the number of your entries. The call raises a `PermitNotFoundError` and removes nothing when a resource instance doesn't exist in the tenant of its entry. Deleting an instance removes the roles on it, so leave out the instances that you deleted.

> **Note: After a bulk call that takes access away**
>
> A policy decision point (PDP) gets the change a moment after the call returns, and still allows the users until then. A bulk call can't wait for the PDP. See [Send facts through the PDP](/sdk/python/configuration/#facts-via-pdp) for the calls that can.

## Bulk relationship tuples

Relationship tuples link resource instances for relationship-based access control (ReBAC) policies. `relationship_tuples.bulk_create()` takes the subject, the relation, and the object of each tuple. A tuple that exists already stays as it is:

**asyncio**

```python
await permit.api.relationship_tuples.bulk_create(
    [
        {"subject": "folder:finance", "relation": "parent", "object": "document:report-7",
         "tenant": "acme-corp"},
        {"subject": "folder:finance", "relation": "parent", "object": "document:report-8",
         "tenant": "acme-corp"},
    ]
)
for found in await permit.api.relationship_tuples.list():
    print(found.subject, found.relation, found.object)
```

**Sync**

```python
permit.api.relationship_tuples.bulk_create(
    [
        {"subject": "folder:finance", "relation": "parent", "object": "document:report-7",
         "tenant": "acme-corp"},
        {"subject": "folder:finance", "relation": "parent", "object": "document:report-8",
         "tenant": "acme-corp"},
    ]
)
for found in permit.api.relationship_tuples.list():
    print(found.subject, found.relation, found.object)
```

```text
folder:finance parent document:report-7
folder:finance parent document:report-8
```

`relationship_tuples.bulk_delete()` takes the same three fields, without the tenant. It skips a tuple that doesn't exist between two existing instances, and raises a `PermitNotFoundError` when one of the instances or the relation doesn't exist:

**asyncio**

```python
await permit.api.relationship_tuples.bulk_delete(
    [{"subject": "folder:finance", "relation": "parent", "object": "document:report-7"}]
)
print([found.object for found in await permit.api.relationship_tuples.list()])
```

**Sync**

```python
permit.api.relationship_tuples.bulk_delete(
    [{"subject": "folder:finance", "relation": "parent", "object": "document:report-7"}]
)
print([found.object for found in permit.api.relationship_tuples.list()])
```

After the first example, the code prints:

```text
['document:report-8']
```

For the rules of a tuple, such as when a tenant is required, see [Manage relationship tuples](/sdk/python/relationship-tuple/relationship-tuples/).

## Create or replace roles in bulk

`roles.bulk_replace()` writes tenant roles and resource roles. `key` and `name` are required:

**asyncio**

```python
result = await permit.api.roles.bulk_replace(
    [
        {"key": "viewer", "name": "Viewer", "permissions": ["document:read"]},
        {"key": "author", "name": "Author", "extends": ["viewer"],
         "permissions": ["document:write"]},
        {"key": "owner", "name": "Owner", "resource": "document",
         "permissions": ["read", "write"]},
    ]
)
print("Created:", result.created)
print("Updated:", result.updated)
```

**Sync**

```python
result = permit.api.roles.bulk_replace(
    [
        {"key": "viewer", "name": "Viewer", "permissions": ["document:read"]},
        {"key": "author", "name": "Author", "extends": ["viewer"],
         "permissions": ["document:write"]},
        {"key": "owner", "name": "Owner", "resource": "document",
         "permissions": ["read", "write"]},
    ]
)
print("Created:", result.created)
print("Updated:", result.updated)
```

In an environment that has only the role `viewer` of the three, the code prints:

```text
Created: ['author', 'document#owner']
Updated: ['viewer']
```

A role with a `resource` is a role of that resource, and its permissions are action keys. In the result, such a role is written as `document#owner`. A role without a `resource` is a tenant role, and its permissions have the form `<resource>:<action>`.

> **Warning: A replaced role loses what the entry leaves out**
>
> When the role exists, the call removes the description, the attributes, and the permissions to single actions that the entry doesn't name. Without `extends`, the role keeps the roles that it extends, and `"extends": []` removes them. To add a permission to a role, use [`roles.assign_permissions()`](/sdk/python/role/assign-permissions/).

## Results and errors of bulk calls

Most bulk methods report nothing about each entry. To confirm what a call changed, read the objects with a [list method](/sdk/python/lists-and-pagination/).

| Error | Cause |
| --- | --- |
| `pydantic.ValidationError` | An entry has no required field, or a value has the wrong type. The SDK sends no request. |
| `PermitApiDetailedError` with `status_code` 403 | The call has more entries than the limit, or the API key may not change the environment. |
| `PermitAlreadyExistsError` | `users.bulk_create()` or `tenants.bulk_create()` got an object that exists. Or a role assignment names a resource instance of another tenant. |
| `PermitNotFoundError` | An entry names an object that doesn't exist, such as the role of an assignment. |
| `PermitValidationError` | The Permit API doesn't accept a field, or the call has too many relationship tuples. |
| `PermitApiError` with `status_code` 400 | The list is empty, or a relationship tuple isn't valid, for example because its two objects are in different tenants. |
| `PermitConnectionError` | There was no answer. The API can have stored all the entries or none. |

The SDK sends an empty list as it is, so skip the call when there is nothing to do: `if keys: await permit.api.users.bulk_delete(keys)`.

When the Permit API refuses a bulk call, it stores none of the entries. A `PermitConnectionError` says nothing about that. All bulk methods except `users.bulk_create()` and `tenants.bulk_create()` are safe to send again. A repeated `tenants.bulk_delete()` raises a `PermitNotFoundError` when the first request already deleted the tenants. After a repeated call, a report doesn't count what the first request did. See [Repeat a request yourself](/sdk/python/errors-and-retries/#retry-policy).

This code shows where the error is, for an entry without its key:

**asyncio**

```python
from pydantic import ValidationError

try:
    await permit.api.users.bulk_replace([{"key": "john@permit.io"}, {"first_name": "Jane"}])
except ValidationError as error:
    for problem in error.errors():
        print(problem["loc"], problem["msg"])
```

**Sync**

```python
from pydantic import ValidationError

try:
    permit.api.users.bulk_replace([{"key": "john@permit.io"}, {"first_name": "Jane"}])
except ValidationError as error:
    for problem in error.errors():
        print(problem["loc"], problem["msg"])
```

The first number is the position of the argument in the method, and the second one is the index of the entry in the list:

```text
(1, 1, 'key') Field required
```

## Next steps

- [Lists and pagination in the Python SDK](/sdk/python/lists-and-pagination/)
- [Sync a user](/sdk/python/user/sync/)
- [Copy an environment](/sdk/python/environment-administration/#copy-an-environment) as a background task
- [Perform bulk operations with the Permit API](/how-to/bulk-operations/)
