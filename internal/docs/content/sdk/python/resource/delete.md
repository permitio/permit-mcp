path: /sdk/python/resource/delete/
title: Delete a resource with the Python SDK

# Delete a resource with the Python SDK

`permit.api.resources.delete` deletes a resource from a Permit.io environment with everything that belongs to the resource, such as its instances and the roles that users have on them. This reference is for Python developers who maintain their policy schema from code. It describes version 4 of the `permit` package.

To delete one action, attribute, role, or relation, see Delete one part of a resource. To delete one object, such as one document, use [`permit.api.resource_instances.delete`](/sdk/python/resource-instance/resource-instances/#delete-a-resource-instance).

## Signature and parameter

`await permit.api.resources.delete(resource_key)`

| Parameter | Type | Required | Description |
| --- | --- | --- | --- |
| `resource_key` | `str` | Yes | The key of the resource, such as `document`, or the ID that Permit gave the resource. |

The method returns `None`.

> **Warning: You can't restore a deleted resource**
>
> A resource that you create later with the same key starts without the old roles, permissions, instances, and relationships. Users who had access through them are denied.

## What is deleted with a resource

- The actions and action groups of the resource, and the permissions that roles had for them
- The attributes of the resource, and its resource sets with their rules
- The roles of the resource, and their assignments to users
- The instances of the resource, and their relationship tuples
- The relations of the resource, the relations that other resources have to it, and the role derivations that use these relations

The other resources stay, and so do the users, the tenants, and the roles in tenants.

## Example: delete a resource

The example deletes the resource `folder` and then shows what happened to `document`, which had a relation to it. Set `PERMIT_API_KEY` to your [environment API key](/overview/get-api-key/) before you run it:

```py
import asyncio
import os

from permit import Permit


async def main() -> None:
    async with Permit(token=os.environ["PERMIT_API_KEY"]) as permit:
        document = await permit.api.resources.get("document")
        print("Relations before:", list(document.relations))

        await permit.api.resources.delete("folder")

        document = await permit.api.resources.get("document")
        print("Relations after:", list(document.relations))
        documents = await permit.api.resource_instances.list(resource_key="document")
        print("Documents:", [one.key for one in documents])


asyncio.run(main())
```

```text
Relations before: ['parent']
Relations after: []
Documents: ['budget']
```

The instance of `document` stays, without its relationship to a folder.

The other examples on this page go inside the `async with` block of this program. With the [blocking client](/sdk/python/quickstart_python_sync/), import `Permit` from `permit.sync`, open it with `with`, and call the same methods without `await`.

## Example: delete a resource that may not exist

`delete` raises a `PermitNotFoundError` when there is no such resource, so a mistyped key doesn't go unnoticed. If your code only needs the resource to be gone, catch the error:

```py
from permit import PermitNotFoundError

try:
    await permit.api.resources.delete("invoice")
    print("Deleted")
except PermitNotFoundError:
    print("There was no such resource")
```

```text
There was no such resource
```

## Delete one part of a resource

These methods delete one part and return `None`. The first argument is the key or the ID of the resource, and the second is the key or the ID of the part:

| Part | Method | Also deleted |
| --- | --- | --- |
| An action | `permit.api.resource_actions.delete` | The permissions and the condition set rules that allow the action. Action groups lose it. |
| An action group | `permit.api.action_groups.delete` | The permissions that name the group. The actions stay. |
| An attribute | `permit.api.resource_attributes.delete` | The resource sets of this resource whose conditions use the attribute, the sets below them, and the rules of all these sets. |
| A resource role | `permit.api.resource_roles.delete` | The role's permissions, its assignments to users, its derivations, and the derivations that give other roles to users who have it. |
| A relation | `permit.api.resource_relations.delete` | The relationship tuples with the relation, and the role derivations that use it. |
| A role derivation | `permit.api.resource_roles.delete_role_derivation` | Nothing. |

Each of these methods can take access away from users.

### Delete an action

`await permit.api.resource_actions.delete(resource_key, action_key)` also takes the action out of every role:

```py
await permit.api.resource_actions.delete("document", "update")

print((await permit.api.roles.get("editor")).permissions)
print((await permit.api.resource_roles.get("document", "editor")).permissions)
```

```text
['document:read']
['read']
```

### Delete an attribute

`await permit.api.resource_attributes.delete(resource_key, attribute_key)` deletes the definition of the attribute, and the resource sets of attribute-based access control (ABAC) that depend on the attribute. The Permit API keeps a resource set that uses the attribute only inside a `not`, and the sets of other resources. Read the conditions of your resource sets before you delete an attribute:

```py
await permit.api.resource_attributes.delete("document", "classification")
print(await permit.api.resource_attributes.list("document"))
```

```text
[]
```

### Delete a resource role

`await permit.api.resource_roles.delete(resource_key, role_key)` takes the role away from every user who has it on an instance. In this example, John is a `reader` of one document until the role is deleted:

```py
john = "john@permit.io"
await permit.api.users.assign_role(
    {"user": john, "role": "reader", "resource_instance": "document:budget"}
)
print([one.role for one in await permit.api.users.get_assigned_roles(john)])

await permit.api.resource_roles.delete("document", "reader")
print([one.role for one in await permit.api.users.get_assigned_roles(john)])
```

```text
['editor', 'reader']
['editor']
```

Roles that extend the deleted role stay, without the permissions that they had from it.

### Delete a relation

`await permit.api.resource_relations.delete(resource_key, relation_key)` deletes the relation and every relationship tuple that uses the relation:

```py
print(len(await permit.api.relationship_tuples.list(relation_key="parent")))

await permit.api.resource_relations.delete("document", "parent")
print(len(await permit.api.relationship_tuples.list(object_key="document:budget")))
```

```text
1
0
```

### Delete a role derivation

`await permit.api.resource_roles.delete_role_derivation(resource_key, role_key, derivation_rule)` takes the same rule as [`create_role_derivation`](/sdk/python/resource/create/#create-a-role-derivation). Users keep the role that they have on the related resource, and lose the derived one:

```py
from permit import PermitNotFoundError

rule = {"role": "owner", "on_resource": "folder", "linked_by_relation": "parent"}
await permit.api.resource_roles.create_role_derivation("document", "editor", rule)

await permit.api.resource_roles.delete_role_derivation("document", "editor", rule)

try:
    await permit.api.resource_roles.delete_role_derivation("document", "editor", rule)
except PermitNotFoundError:
    print("The role has no such derivation")
```

```text
The role has no such derivation
```

## Errors

| Error | Cause |
| --- | --- |
| `ValueError` | A key is empty, or holds a character that a URL path can't hold, such as `/`. The SDK sends nothing. |
| `pydantic.ValidationError` | A key is `None`, `True`, or `False`, or a value such as a list. The SDK sends nothing. |
| `PermitNotFoundError` | Status 404: the environment has no resource with that key or ID, or the resource doesn't have the part. |
| `PermitApiError` | Status 401 or 403: the API key is wrong, or it has no access to the environment. |
| `PermitConnectionError` | The Permit API can't be reached, or the request took longer than its timeout. |

After a server error or a `PermitConnectionError`, the resource or the part can be deleted already. Call the method again, and treat a `PermitNotFoundError` of the second call as success. See [Handle errors and retries in the Python SDK](/sdk/python/errors-and-retries/).

A policy decision point (PDP) can still allow a user for a moment after a delete returns, until the change reaches it.

## Related resource methods

- [Create a resource with the Python SDK](/sdk/python/resource/create/)
- [Update a resource with the Python SDK](/sdk/python/resource/update/)
- [Delete a resource instance with the Python SDK](/sdk/python/resource-instance/resource-instances/#delete-a-resource-instance)
- [Delete a role with the Python SDK](/sdk/python/role/delete/)
