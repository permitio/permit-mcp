path: /how-to/ownership/
title: Model Ownership

# Model Ownership

Set up resource ownership in Permit.io, so that users can act on the resources they own. This guide is for developers who need an ownership rule and want to choose between attribute-based access control (ABAC) and relationship-based access control (ReBAC).

Both approaches implement this example:

> **Tip: Example**
>
> `Bob`, a user in your application, can read, update, and delete the files he owns.

## Choose an approach

| Approach | How ownership is stored | Strengths | Limitations |
| --- | --- | --- | --- |
| ABAC | An `owner` attribute on each resource | Per-resource control, with no relationship data to sync | Can't follow application relationships, such as a file inside a folder. You set the owner on every resource. |
| ReBAC | An owner role on a parent resource, derived to its children | Ownership follows your resource hierarchy | More parts to model: relations, resource roles, role derivations, and instance relationships |

> **Note: Ownership with roles**
>
> You can also model ownership with role-based access control (RBAC) roles. Roles don't refer to a specific resource, so you would need a separate role for each user and each resource. This approach doesn't scale beyond a few resources.

## Prerequisites

- A Permit.io account with a project and an environment. See the [Quickstart](/quickstart/).
- A resource called `file`. For the ReBAC approach, also a resource called `folder`. Enter the names in lowercase: Permit fills **Key** from the name and keeps uppercase letters, and the checks on this page use the keys `file` and `folder`. Some screenshots show `File`. See [Policy basics](/how-to/build-policies/policy-basics/#define-resources-and-actions).
- For the ABAC approach, a role called `user`, assigned to the user `Bob` on the **Directory** screen.
- To verify with a check: a Permit SDK connected to a policy decision point (PDP). See [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

## ABAC

ABAC decides access based on attributes of users and resources. For ownership, each file has an `owner` attribute. A resource set matches the files whose `owner` equals the key of the user who makes the request, and you grant that resource set its actions.

> **Tip: Example**
>
> (Image: Diagram of the user Bob connected to the Bob's Files folder and to File1, File2, and File3, each with the attribute Owner: Bob, and the conditions User.id == File.owner and User.id == Folder.owner)

### Set up ABAC ownership in Permit

1. Sign in to the [Permit dashboard](https://app.permit.io).
2. Open **Policy** and select the **Resources** tab. Find the `file` resource and click **Add Attributes**. (Image: Resources tab with the File resource and the Add Attributes link)
3. In the resource editor, under **ABAC Options**, click **Add attribute**. (Image: Resource editor with the ABAC Options section)
4. Name the attribute `owner`, set its type to **String**, and click **Save**. (Image: ABAC Options with the owner attribute of type String)
5. Select the **ABAC Rules** tab and create a resource set:
   - Name: `file ownership` (key `file_ownership`)
   - Resource type: `file`
   - Condition: `resource.owner` `equals (ref)` `user.key` (Image: Resource Set form named file ownership for the File resource type, with the condition resource.owner equals (ref) user.key)
6. Select the **Policy Editor** tab. Under the `user` role, select `read`, `update`, and `delete` for the `file ownership` resource set, and save. (Image: Policy Editor with the file ownership resource set)

The resource set matches a file when its `owner` attribute equals the `user.key` of the user who makes the request.

### Verify ABAC ownership

Call `permit.check()` for `Bob` on a file, and pass the `owner` attribute:

- `permit.check("Bob", "update", { type: "file", attributes: { owner: "Bob" } })` returns `true`.
- The same check with `owner: "Alice"` returns `false`.

## ReBAC

ReBAC decides access based on relationships between resource instances. For ownership, a user who owns a folder also owns every file in the folder, through a parent-child relationship between the folder and its files.

> **Tip: Example**
>
> (Image: Graph of Bob as Owner of the Bob's Files folder, which is the Parent of the Bob's Pics and Bob's Docs folders, each of which is the Parent of files)

The ReBAC policy for this graph is:

A user who is assigned the role `folder#owner` is also assigned the role `file#owner` when the `folder` instance is the `parent` of a `file` instance.

If a file is in a folder (a parent-child relationship), and a user owns the folder, the user also owns the files in the folder.

### Set up ReBAC ownership in Permit

1. Sign in to the [Permit dashboard](https://app.permit.io).
2. Open **Policy** and select the **Resources** tab. Click **Add Roles** on a resource. (Image: Resources tab with the Add Roles and Add Attributes links for the File resource)
3. Under **ReBAC Options**, add a resource role named `owner` to both the `file` and `folder` resources. In the `folder` resource, add the relation `folder` **is parent of** `file`. (Image: ReBAC Options of the folder resource with the folder#owner role and the relation folder is parent of file)
4. Define a role derivation: `folder#owner` derives `file#owner` when the folder is the parent of the file. See [Define role derivations](/how-to/build-policies/rebac/building-rebac-policies/#defining-role-derivations).
5. Select the **Policy Editor** tab. Select `create`, `delete`, `read`, and `update` for `file#owner` on `file`, and for `folder#owner` on `folder`. (Image: Policy Editor with all file actions selected for file#owner and all folder actions selected for folder#owner)
6. Open the **Directory** screen, select the **Instances** tab, and create a `folder` instance with the key `Bobs_Files`.
7. On the **Directory** screen, click **Add user**. Create the user `Bob`, and under **Assigned Resource Roles**, assign `folder` : `Bobs_Files` # `owner`. (Image: Create a new user form for Bob with the resource role folder Bobs_Files owner)
8. On the **Instances** tab, create a `file` instance, such as `bobs_picture`. Under **Relationships**, add `folder` `Bobs_Files` **is parent of** `file` `bobs_picture`. (Image: New Resource Instance form for the file bobs_picture with the relationship folder Bobs_Files is parent of file bobs_picture)

Because the `Bobs_Files` folder is the parent of the `bobs_picture` file, Bob's `folder#owner` role on the folder derives the `file#owner` role on the file. The permissions of `file#owner` apply to every file you add to the folder.

### Verify ReBAC ownership

- `permit.check("Bob", "update", "file:bobs_picture")` returns `true`, through the derived `file#owner` role.
- For a file instance without a relationship to `Bobs_Files`, the same check returns `false`.

## Next steps

- [ABAC design patterns](/how-to/build-policies/abac/patterns/): other ways to model ownership with attributes.
- [Building ReBAC policies](/how-to/build-policies/rebac/building-rebac-policies/): relations, resource roles, and role derivations in detail.
- [Mix and Match Policies](/how-to/build-policies/overview/): combine ABAC and ReBAC with RBAC.
