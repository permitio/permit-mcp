path: /overview/create-a-rebac-policy/
title: Create a ReBAC Policy

# Create a ReBAC Policy

Build a relationship-based access control (ReBAC) policy in the Permit.io dashboard, then test it with a permission check. This walkthrough is for developers who have built a role-based access control (RBAC) policy and need permissions that follow relationships between objects. You model dashboards that contain widgets, so a role on a dashboard gives a role on every widget in it.

## Prerequisites

- A Permit.io account with a project and environment ([Configure your first RBAC policy](/overview/configure-your-first-rbac-policy/))
- The ReBAC concepts of resource roles, relations, and role derivations ([ReBAC overview](/how-to/build-policies/rebac/overview/), [Policy basics](/how-to/build-policies/policy-basics/))
- To run the test check: an initialized Permit SDK connected to a policy decision point (PDP) ([Use the Permit API and SDK](/overview/use-the-permit-api-and-sdk/))

## Define the policy schema

The example is a dashboarding system with two resource types. `Dashboard` is the parent. `Widget` is the child. Each resource has its own roles: Owner, Viewer, and Analyst on dashboards, and Owner, Viewer, and Editor on widgets. A role on a dashboard gives a matching role on every widget in that dashboard.

(Image: Diagram of the Dashboard and Widget resources: Dashboard is parent of Widget, each has three resource roles, and Dashboard Owner and Viewer derive Widget Editor and Viewer)

The schema has four parts: resources with their roles, the relation between the resources, role derivations, and permissions.

## 1. Create the resources and their roles

In the Permit dashboard, open **Policy**, select the **Resources** tab, and click **Add Resource**.

(Image: Empty Resources tab in the Permit Policy screen with the Add Resource button)

### 1. Create the Dashboard resource

Enter these details, then click **Save**:

| Field | Value |
| --- | --- |
| Name | `Dashboard` |
| Actions | `view`, `remove-widget`, `add-widget`, `edit`, `delete`, `create` |
| Roles on this resource | `Owner`, `Viewer`, `Analyst` |

### 2. Create the Widget resource

Click **Add Resource** again, enter these details, then click **Save**:

| Field | Value |
| --- | --- |
| Name | `Widget` |
| Actions | `view`, `edit`, `delete`, `create` |
| Roles on this resource | `Owner`, `Viewer`, `Editor` |

### 3. Check the resources list

The Resources tab lists both resources, with their keys and instance roles, such as `Dashboard#Analyst` and `Widget#Editor`.

(Image: Resources tab listing the Dashboard and Widget resources with their keys and instance roles)

## 2. Define the relation between the resources

A relation connects two resource types. Here, `Dashboard` is the parent of `Widget`.

### 1. Open the resource editor

In the **Resources** tab, click the three-dot menu of the `Dashboard` resource and select **Edit**.

(Image: Three-dot menu of the Dashboard resource with the Edit option)

### 2. Add the parent relation

In the **Relations** section, click **Add Relation** and set `Dashboard` **is parent of** `Widget`.

(Image: Relations section of the resource editor with the relation Dashboard is parent of Widget)

### 3. Save the relation

Click **Save**. `Dashboard` is the parent of `Widget`. You can derive widget roles from dashboard roles.

## 3. Define role derivations

A [role derivation](/how-to/build-policies/rebac/building-rebac-policies/#defining-role-derivations) gives a user a role on one resource instance because of the user's role on a related instance.

### 1. Open the Roles tab

In **Policy**, select the **Roles** tab. The tab lists every resource role, such as `Dashboard#Owner` and `Widget#Editor`.

(Image: Roles tab listing the Dashboard and Widget resource roles with their keys and resource types)

### 2. Add the derivations

Add these two derivations to the Widget resource roles. For the dashboard steps that create a derivation, see [Define role derivations](/how-to/build-policies/rebac/building-rebac-policies/#defining-role-derivations).

| Derived role | Derived from | Meaning |
| --- | --- | --- |
| `Widget#Editor` | `Dashboard#Owner`, where `Dashboard` **is parent of** `Widget` | A user who is `Owner` of a Dashboard instance becomes `Editor` of every Widget instance under that dashboard. |
| `Widget#Viewer` | `Dashboard#Viewer`, where `Dashboard` **is parent of** `Widget` | A user who is `Viewer` of a Dashboard instance becomes `Viewer` of every Widget instance under that dashboard. |

The first video adds the `Dashboard#Owner` to `Widget#Editor` derivation:

The second video adds the `Dashboard#Viewer` to `Widget#Viewer` derivation:

### 3. Save the role derivations

Save the changes. Each derivation shows as a rule, for example `Dashboard#Owner` to `Widget#Editor` if Dashboard is parent of Widget.

(Image: Derivation rule: Dashboard#Owner derives Widget#Editor if Dashboard is parent of Widget) (Image: Derivation rule: Dashboard#Viewer derives Widget#Viewer if Dashboard is parent of Widget)

## 4. Configure permissions

In **Policy** > **Policy Editor**, check the actions each resource role can perform, then click **Save Changes**.

### 1. Dashboard permissions

| Role | Actions |
| --- | --- |
| Owner | `view`, `create`, `edit`, `delete`, `add-widget`, `remove-widget` |
| Viewer | `view` |
| Analyst | `view`, `add-widget`, `remove-widget` |

(Image: Policy Editor grid with the Dashboard actions checked for the Dashboard resource roles)

### 2. Widget permissions

| Role | Actions |
| --- | --- |
| Owner | `view`, `create`, `edit`, `delete` |
| Viewer | `view` |
| Editor | `view`, `edit` |

(Image: Policy Editor grid with the Widget actions checked for the Widget resource roles)

## Add the policy data

The schema is complete. Next, add the data the policy evaluates: users, resource instances, a relationship between the instances, and role assignments.

The following diagram shows the two ways a user reaches a widget under this schema. A user can hold a role directly on a widget, or hold a role on the dashboard, in which case the relation and the role derivations carry that role to every widget under the dashboard. The diagram uses example instance names, not the ones you create below.

(Image: Diagram of users with roles on a Dashboard instance and on Widget instances related to that dashboard)

## 5. Add data and test the policy

### 1. Create users

In **Directory**, click **Add user** and create two users. Don't give them top-level roles. You assign each user an instance role in the **Assign instance roles** step below, so that only the instance roles and the derivations decide the checks.

| User | Key | Email |
| --- | --- | --- |
| John Smith | `johnsmith` | `john@smith.com` |
| Anna Smith | `annasmith` | `anna@smith.com` |

### 2. Create resource instances and their relationship

Create a Widget instance, `data_consumption`, under a Dashboard instance, `data`.

1. In **Directory**, open the **Instances** tab and click **Add Instance**.
2. In **Resource Type**, select `Dashboard`.
3. In **Instance Key**, enter `data`.
4. In **Tenant**, select **Default Tenant**.
5. Under **Relationships**, click **Add Relationship** and set `Dashboard` `data` **is parent of** `Widget` `data_consumption`.
6. Click **Save**.

The Instances tab lists `Widget` `data_consumption` and `Dashboard` `data`, each with one relationship. Permit creates the `data_consumption` Widget instance from the relationship.

### 3. Assign instance roles

Give each user one instance role. John Smith gets a role directly on the widget. Anna Smith gets a role on the dashboard, so the role derivation from step 3 is what gives her access to the widget.

1. In **Directory**, open the **Users** tab, click the three-dot menu of John Smith, and select **Edit**.
2. Under **Instance Access**, click **Add Instance Access**.
3. Select `Widget`, enter the instance `data_consumption`, and select the role `Owner`.
4. Click **Save**.
5. Repeat steps 1 to 4 for Anna Smith, this time selecting `Dashboard`, the instance `data`, and the role `Owner`.

John Smith's row shows `Widget:data_consumption#Owner` under **Instance Access**, and Anna Smith's row shows `Dashboard:data#Owner`.

### 4. Test the policy with a permission check

Call `permit.check()` with a user key, an action, and the widget instance. The resource object holds the resource type, the instance key, and the tenant. To create the client that the samples use, see [Use the Permit API and SDK](/overview/use-the-permit-api-and-sdk/). Run these three checks:

**Node.js**

```js
const widget = { type: "Widget", key: "data_consumption", tenant: "default" };

// John is Owner of the widget itself
const johnEdit = await permit.check("johnsmith", "edit", widget);
console.log("johnsmith edit:", johnEdit);

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
const annaEdit = await permit.check("annasmith", "edit", widget);
console.log("annasmith edit:", annaEdit);

// The derivation gives Anna only Widget#Editor, which doesn't have delete
const annaDelete = await permit.check("annasmith", "delete", widget);
console.log("annasmith delete:", annaDelete);
```

**Go**

```go
widget := permit.Resource{Type: "Widget", Key: "data_consumption", Tenant: "default"}

// John is Owner of the widget itself
johnEdit, err := client.Check(ctx, permit.User{Key: "johnsmith"}, "edit", widget)
if err != nil {
	log.Fatal(err)
}
fmt.Println("johnsmith edit:", johnEdit)

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
annaEdit, err := client.Check(ctx, permit.User{Key: "annasmith"}, "edit", widget)
if err != nil {
	log.Fatal(err)
}
fmt.Println("annasmith edit:", annaEdit)

// The derivation gives Anna only Widget#Editor, which doesn't have delete
annaDelete, err := client.Check(ctx, permit.User{Key: "annasmith"}, "delete", widget)
if err != nil {
	log.Fatal(err)
}
fmt.Println("annasmith delete:", annaDelete)
```

**.NET**

```csharp
using PermitSDK;

var widget = new Resource("Widget") { Key = "data_consumption", Tenant = "default" };

// John is Owner of the widget itself
bool johnEdit = await permit.CheckAsync("johnsmith", "edit", widget);
Console.WriteLine($"johnsmith edit: {johnEdit}");

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
bool annaEdit = await permit.CheckAsync("annasmith", "edit", widget);
Console.WriteLine($"annasmith edit: {annaEdit}");

// The derivation gives Anna only Widget#Editor, which doesn't have delete
bool annaDelete = await permit.CheckAsync("annasmith", "delete", widget);
Console.WriteLine($"annasmith delete: {annaDelete}");
```

**Java**

```java
import io.permit.client.Resource;
import io.permit.client.User;

Resource widget = Resource.of("Widget", "data_consumption").inTenant("default");

// John is Owner of the widget itself
boolean johnEdit = permit.check(User.of("johnsmith"), "edit", widget);
System.out.println("johnsmith edit: " + johnEdit);

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
boolean annaEdit = permit.check(User.of("annasmith"), "edit", widget);
System.out.println("annasmith edit: " + annaEdit);

// The derivation gives Anna only Widget#Editor, which doesn't have delete
boolean annaDelete = permit.check(User.of("annasmith"), "delete", widget);
System.out.println("annasmith delete: " + annaDelete);
```

**Python**

```python
widget = {"type": "Widget", "key": "data_consumption", "tenant": "default"}

# John is Owner of the widget itself
john_edit = await permit.check("johnsmith", "edit", widget)
print("johnsmith edit:", john_edit)

# Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
anna_edit = await permit.check("annasmith", "edit", widget)
print("annasmith edit:", anna_edit)

# The derivation gives Anna only Widget#Editor, which doesn't have delete
anna_delete = await permit.check("annasmith", "delete", widget)
print("annasmith delete:", anna_delete)
```

**Ruby**

```ruby
widget = { type: 'Widget', key: 'data_consumption', tenant: 'default' }

# John is Owner of the widget itself
john_edit = permit.check('johnsmith', 'edit', widget)
puts "johnsmith edit: #{john_edit}"

# Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
anna_edit = permit.check('annasmith', 'edit', widget)
puts "annasmith edit: #{anna_edit}"

# The derivation gives Anna only Widget#Editor, which doesn't have delete
anna_delete = permit.check('annasmith', 'delete', widget)
puts "annasmith delete: #{anna_delete}"
```

**PHP**

```php
use Permit\CheckResource;

$widget = new CheckResource('Widget', 'data_consumption', tenant: 'default');

// John is Owner of the widget itself
$johnEdit = $permit->check('johnsmith', 'edit', $widget);
echo 'johnsmith edit: ', json_encode($johnEdit), "\n";

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
$annaEdit = $permit->check('annasmith', 'edit', $widget);
echo 'annasmith edit: ', json_encode($annaEdit), "\n";

// The derivation gives Anna only Widget#Editor, which doesn't have delete
$annaDelete = $permit->check('annasmith', 'delete', $widget);
echo 'annasmith delete: ', json_encode($annaDelete), "\n";
```

**Erlang**

```erlang
Widget = #{type => ~"Widget", key => ~"data_consumption", tenant => ~"default"}.

%% John is Owner of the widget itself
{ok, JohnEdit} = permitio:check(Permit, ~"johnsmith", ~"edit", Widget).
io:format("johnsmith edit: ~p~n", [JohnEdit]).

%% Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
{ok, AnnaEdit} = permitio:check(Permit, ~"annasmith", ~"edit", Widget).
io:format("annasmith edit: ~p~n", [AnnaEdit]).

%% The derivation gives Anna only Widget#Editor, which doesn't have delete
{ok, AnnaDelete} = permitio:check(Permit, ~"annasmith", ~"delete", Widget).
io:format("annasmith delete: ~p~n", [AnnaDelete]).
```

**C++**

```cpp
permit::Resource widget("Widget", "data_consumption");
widget.tenant = "default";
std::cout << std::boolalpha;

// John is Owner of the widget itself
const bool john_edit = client.check("johnsmith", "edit", widget);
std::cout << "johnsmith edit: " << john_edit << '\n';

// Anna is Owner of the parent dashboard, so the derivation gives her Widget#Editor
const bool anna_edit = client.check("annasmith", "edit", widget);
std::cout << "annasmith edit: " << anna_edit << '\n';

// The derivation gives Anna only Widget#Editor, which doesn't have delete
const bool anna_delete = client.check("annasmith", "delete", widget);
std::cout << "annasmith delete: " << anna_delete << '\n';
```

The example prints this output. .NET and Python write the values as `True` and `False`.

```text
johnsmith edit: true
annasmith edit: true
annasmith delete: false
```

Each decision comes from a different path through the policy:

| Check | Result | Why |
| --- | --- | --- |
| `johnsmith` `edit` on `Widget:data_consumption` | `true` | John holds `Widget#Owner` on the instance, and Widget Owner has `edit`. |
| `annasmith` `edit` on `Widget:data_consumption` | `true` | Anna holds `Dashboard#Owner` on `data`. `Dashboard` is parent of `Widget`, so the derivation from step 3 gives her `Widget#Editor`, which has `edit`. |
| `annasmith` `delete` on `Widget:data_consumption` | `false` | The derivation gives Anna `Widget#Editor` only, and Widget Editor has `view` and `edit`, not `delete`. |

The second check is the one that proves the role derivation works. If it returns `false`, confirm that the `Dashboard#Owner` to `Widget#Editor` derivation is saved in step 3, that the `data` dashboard is the parent of the `data_consumption` widget in step 5, and that both instances are in the `default` tenant.

Each decision also appears on the **Audit Log** screen of the Permit dashboard.

## What's next?

- [Sync role assignments, resource instances, and relationship tuples](/overview/sync-applications-data/)
- [Build ReBAC policies: relations and role derivations in depth](/how-to/build-policies/rebac/building-rebac-policies/)
- [Check permissions on resource instances](/how-to/enforce-permissions/check/)

Next: sync ReBAC data from your application.
