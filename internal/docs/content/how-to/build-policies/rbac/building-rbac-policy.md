path: /how-to/build-policies/rbac/building-rbac-policy/
title: Building an RBAC Policy

# Building an RBAC Policy

Build a role-based access control (RBAC) policy in the Permit.io dashboard, assign a role to a user, and confirm the permission with a check. This tutorial is for developers building their first policy in Permit.

The tutorial builds this policy:

> **Info: Example policy**
>
> **An administrator in a company can perform all actions on documents. A customer can only read documents.**

## Prerequisites

- A Permit.io account with a project and an environment. See the [Quickstart](/quickstart/).
- To run the check at the end: your environment API key ([Get your API key](/overview/get-api-key/)) and a Permit SDK connected to a policy decision point (PDP). See [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

For the definitions of roles, resources, and actions, see [RBAC components](/how-to/build-policies/rbac/components/).

## 1. Create the admin and customer roles

Create two top-level roles, `Admin` and `Customer`. A top-level role applies to a user across a whole tenant.

1. In the Permit dashboard, open **Policy** and select the **Roles** tab.
2. Create a role. The **New Role** panel opens.
3. Enter `Admin` in **Name**. Permit fills **Key** from the name. The key is the identifier you use in `permit.check()` and in the API.
4. Click **Save**.
5. Repeat steps 2 to 4 for a role named `Customer`.

The **Roles** tab then lists both roles with their keys in the **KEY** column. You create each role in the **New Role** panel:

(Image: New Role panel on the Roles tab with the name Admin, the key Admin, and an optional description)

(Image: New Role panel on the Roles tab for the Customer role)

## 2. Create the document resource

Every resource you create is available to every role in the environment. Until you create a resource, the Policy Editor has no permissions to show.

(Image: Policy Editor with no resources, prompting you to create a resource)

1. Select the **Resources** tab and create a resource. The **New Resource** panel opens.
2. Enter `document` in **Name**. Permit fills **Key** from the name.
3. In **Actions**, type `read`, `create`, `update`, and `delete`, and press Enter after each action. An action that you type without pressing Enter is not added.
4. Click **Save**.

(Image: New Resource panel with the name document, the key document, and the read, create, update, and delete actions)

After you save the resource, the Policy Editor lists the `document` actions under each role:

(Image: Policy Editor block view with the Admin and Customer roles, each listing the create, delete, read, and update actions of the document resource)

## 3. Grant permissions to the roles

1. Select the **Policy Editor** tab.
2. Under the `Admin` role, select `create`, `delete`, `read`, and `update` for `document`.
3. Under the `Customer` role, select `read` for `document`.
4. Click **Save Changes** in the bar that counts your unsaved changes.

The example policy is complete: the `Admin` role can perform all four actions on `document`, and the `Customer` role can only read.

## 4. Create a user and assign the Admin role

### Add the user in the Directory screen

1. Select **Directory** in the dashboard navigation.
2. Click **Add user**.
3. Enter a key, such as `john@permit.io`. You use the key to identify the user in `permit.check()`.
4. Optionally, enter an email, first name, and last name.
5. Select a tenant, such as **Default Tenant**.
6. Under **Top Level Access**, add the `Admin` role.
7. Click **Save**.

(Image: Create a new user panel with a key, email, first and last name, Default Tenant selected, and the Admin role under Top Level Access)

The Directory screen lists the user with the `Admin` role in the **Top Level Access** column:

(Image: Directory screen for Default Tenant listing John Smith with the Admin role under Top Level Access)

## 5. Check the permission

From your application, call `permit.check()` with the user key, an action, and the resource key. Replace `<YOUR_API_KEY>` with your environment API key:

**Node.js**

```javascript
import { Permit } from "permitio";

const permit = new Permit({
  token: "<YOUR_API_KEY>",
  pdp: "https://cloudpdp.api.permit.io",
});

const permitted = await permit.check("john@permit.io", "delete", "document");

console.log(permitted);
```

**Go**

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/permitio/permit-golang/v2"
)

func main() {
	ctx := context.Background()
	client, err := permit.New(
		permit.WithAPIKey("<YOUR_API_KEY>"),
		permit.WithPDPURL("https://cloudpdp.api.permit.io"),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	permitted, err := client.Check(ctx,
		permit.User{Key: "john@permit.io"},
		"delete",
		permit.Resource{Type: "document"},
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(permitted)
}
```

**.NET**

```csharp
using PermitSDK;

using var permit = new Permit(
    new PermitClientOptions
    {
        ApiKey = "<YOUR_API_KEY>",
        PdpUrl = new Uri("https://cloudpdp.api.permit.io"),
    }
);

bool permitted = await permit.CheckAsync("john@permit.io", "delete", "document");
Console.WriteLine(permitted);
```

**Java**

```java
import io.permit.client.Permit;
import io.permit.client.Resource;
import io.permit.client.User;

Permit permit = Permit.builder()
    .apiKey("<YOUR_API_KEY>")
    .pdpUrl("https://cloudpdp.api.permit.io")
    .build();

boolean permitted = permit.check(
    User.of("john@permit.io"), "delete", Resource.of("document"));
System.out.println(permitted);
```

**Python**

```python
import asyncio

from permit import Permit


async def main():
    async with Permit(token="<YOUR_API_KEY>", pdp="https://cloudpdp.api.permit.io") as permit:
        permitted = await permit.check("john@permit.io", "delete", "document")
        print(permitted)


asyncio.run(main())
```

**Ruby**

```ruby
require 'permit-sdk'

permit = Permit::Client.new(
  api_key: '<YOUR_API_KEY>',
  pdp_url: 'https://cloudpdp.api.permit.io'
)

permitted = permit.check('john@permit.io', 'delete', 'document')
puts permitted
```

**PHP**

```php
use Permit\Permit;

$permit = new Permit(
    apiKey: '<YOUR_API_KEY>',
    pdpUrl: 'https://cloudpdp.api.permit.io',
);

$permitted = $permit->check('john@permit.io', 'delete', 'document');
echo json_encode($permitted), "\n";
```

**Erlang**

```erlang
{ok, Permit} = permitio:start_link(#{
    api_key => ~"<YOUR_API_KEY>",
    pdp_url => ~"https://cloudpdp.api.permit.io"
}).

{ok, Permitted} = permitio:check(Permit, ~"john@permit.io", ~"delete", ~"document").
io:format("~p~n", [Permitted]).
```

**C++**

```cpp
#include <exception>
#include <iostream>

#include <permit/permit.h>

int main() {
  try {
    permit::ClientOptions options;
    options.api_key = "<YOUR_API_KEY>";
    options.pdp_url = "https://cloudpdp.api.permit.io";
    const permit::Client client(options);

    const bool permitted = client.check("john@permit.io", "delete", "document");
    std::cout << std::boolalpha << permitted << '\n';
  } catch (const std::exception& error) {
    std::cerr << error.what() << '\n';
    return 1;
  }
}
```

The program prints `true` (`True` in .NET and Python), because the `Admin` role can delete documents:

```text
true
```

When the resource argument carries no tenant, the SDK sends the check for the tenant `default`, which is the key of **Default Tenant**. The example sends the check to the Cloud PDP, which evaluates RBAC policies, so this tutorial needs no local PDP. An attribute-based access control (ABAC) policy needs an Edge PDP. See [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

Change the arguments to check the other cases:

| User | Action | Resource | Result |
| --- | --- | --- | --- |
| `john@permit.io`, with the `Admin` role | `delete` | `document` | `true` |
| A user with the `Customer` role | `read` | `document` | `true` |
| A user with the `Customer` role | `delete` | `document` | `false` |
| A user with no role in the tenant | `read` | `document` | `false` |

For the check options, and how to pass a tenant, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/). When a check returns `false` and you expected `true`, see [Fix a no_permission denial](/how-to/use-audit-logs/errors/no_permission/).

## Multi-tenancy RBAC in Permit

Top-level roles and their permissions are defined per environment and shared by every tenant in the environment. Role assignments are per tenant: you can assign a user the `Admin` role in one tenant and the `Customer` role in another. The user then has admin permissions only in the first tenant.

To learn more, see [Multi-tenant authorization](/concepts/multi-tenant-authorization/).

## Role attributes

Role attributes are metadata on roles, such as a tier or a region. Use them to tag roles and filter roles through the API, for example to separate the roles that belong to each tenant. To define role attributes, see [Define role attributes](/how-to/build-policies/abac/defining-attributes/#define-role-attributes). To filter roles by attribute, see [List tenant roles filtered by role attributes](/api/examples/filter-role-associations/#list-tenant-roles-filter-by-role-attributes).

## Next steps

- [Building your first ABAC policy](/how-to/build-policies/abac/building-abac-policy/): grant permissions based on user and resource attributes.
- [Building ReBAC policies](/how-to/build-policies/rebac/building-rebac-policies/): grant permissions based on relationships between resource instances.
- [Sync users](/how-to/sync-users/): create users and assign roles from your code.
- [Mix and Match Policies](/how-to/build-policies/overview/): combine RBAC, ABAC, and ReBAC in one policy.
