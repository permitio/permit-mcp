path: /embeddable-uis/element/operation-approval/
title: Operation Approval

# Operation Approval

Embed the Operation Approval element so users must get a reviewer's approval before they perform a sensitive action in your application. This page is for developers who add Permit Elements, the embeddable UI components, to an application. Reviewers approve or deny the requests in the [Approval Management element](/embeddable-uis/element/approval-management/).

(Image: Operation Approval element with a Request Approval button)

## How operation approvals work

1. A user who wants to perform the action enters a reason in the Operation Approval element and clicks **Request Approval**.
2. Your application assigns a reviewer to the request's resource instance, with the Permit SDK or API.
3. The reviewer sees the request in the Approval Management element, and approves or denies it.
4. If the reviewer approves, Permit assigns the requesting user the `_Approved_` role on the resource instance, which grants the `operate` permission. The user keeps the role until your application unassigns it. For an approval that counts once, unassign the role after the action. If the reviewer denies, the user doesn't get the role.
5. When the element has a webhook configured, Permit sends the result to your webhook endpoint. See [Operation Approval webhook](/embeddable-uis/webhooks/#operation-approval-webhook).

For example, a bank lets users transfer funds, and requires a manager's approval for transfers above a set amount. A user requests approval for a large transfer through the Operation Approval element. A manager reviews the request in the Approval Management element and approves or denies the transfer.

(Image: Operation approval flow: an employee requests approval for a bank transfer, the developer assigns a reviewer with the SDK or API, the reviewer approves or denies in the Approval Management element, and Permit triggers a webhook)

## Prerequisites

- A resource in your policy for the operations that need approval, such as `transfer`. See [Configure your first RBAC policy](/overview/configure-your-first-rbac-policy/).
- JWKS or a backend login route set up for element login. See [Embed Permit Elements](/embeddable-uis/embedding-elements/).
- An environment API key for the backend that assigns reviewers. See [Get your API key](/overview/get-api-key/).
- A webhook endpoint, if your backend acts on the approval result. Turn on **Webhook Notification** in the element form and enter the endpoint URL and secret. See [Configure your webhook](/embeddable-uis/webhooks/#configure-your-webhook) and the [Operation Approval payload](/embeddable-uis/webhooks/#operation-approval-webhook). Without a webhook, the result stays in Permit, and your application reads it with the [Operation Approval API](/api/elements/operation_approval/).

## Create the element

### 1. Start a new Operation Approval element

In the [Elements](https://app.permit.io/elements) screen, under **Operation Approval**, click **Create Element**.

(Image: Elements screen with the Create Element button under Operation Approval)

### 2. Select the resource

Select the resource that the element's approvals apply to.

(Image: Operation Approval element form with the resource dropdown)

> **Note: Roles created with the element**
>
> When you create the element, Permit adds four actions to the selected resource (`operate`, `review`, `approve`, and `deny`) and two roles that use them: `_Reviewer_`, which holds `review`, `approve`, and `deny`, and `_Approved_`, which holds `operate`.

### 3. Name the element

Enter a name for the element, and click **Create**.

(Image: Operation Approval element form with the name field and Create button)

## Customize the element

In the element form, you can change:

- The background color and the button color
- The title, the message, and the button text

(Image: Operation Approval element form with color, title, message, and button text settings)

## Show the element in your application

Log the user in and mount the element with the `@permitio/permit-js` package, as in [Log the user in and show the element](/embeddable-uis/embedding-elements/#client-side-login-method-using-frontendonly). For this element, pass these options to `mount()`:

```ts
permit.elements.mount(container, {
  element: "<ELEMENT_KEY>",
  envId: "<YOUR_ENV_ID>",
  tenantKey: "<TENANT_KEY>",
  resourceInstanceKey: "<RESOURCE_INSTANCE_KEY>",
});
```

**Generate Code** on the element's page shows `<ELEMENT_KEY>` and `<YOUR_ENV_ID>` in the iframe `src`: `https://embed.permit.io/<ELEMENT_KEY>?envId=<YOUR_ENV_ID>`. `<RESOURCE_INSTANCE_KEY>` is the key of the resource instance for this request: the key of an existing instance, or a new key.

> **Warning: Set the tenant**
>
> Set `<TENANT_KEY>` to the same tenant key that `permit.elements.login()` logs the user in to. When the two differ, the element loads, but Permit refuses the user's approval request with HTTP 403.

For the login methods that use a backend route, see [Log users in to Permit Elements](/embeddable-uis/element-login/).

## Assign a reviewer to each request

Each request needs its own resource instance key and its own reviewer.

1. Generate a resource instance key for the request, for example `transfer-1`, and pass it to `mount()` as `resourceInstanceKey`. See Show the element in your application.
2. The user enters a reason and clicks **Request Approval**.
3. Assign the reviewer the `_Reviewer_` role on that resource instance.

For a `transfer` resource and the instance key `transfer-1`, the reviewer's role assignment is `transfer:transfer-1#_Reviewer_`. Run the assignment from your backend with your environment API key. Replace `<YOUR_API_KEY>` with that key, `<REVIEWER_USER_KEY>` with the reviewer's user key in Permit, and `<TENANT_KEY>` with the tenant key of the request:

**Node.js**

```js
const { Permit } = require("permitio");

const permit = new Permit({ token: "<YOUR_API_KEY>" });

async function assignReviewer() {
  await permit.api.roleAssignments.assign({
    user: "<REVIEWER_USER_KEY>",
    role: "_Reviewer_",
    resource_instance: "transfer:transfer-1",
    tenant: "<TENANT_KEY>",
  });
}

assignReviewer();
```

**Go**

```go
package main

import (
	"context"
	"log"

	"github.com/permitio/permit-golang/v2"
	"github.com/permitio/permit-golang/v2/models"
)

func main() {
	client, err := permit.New(permit.WithAPIKey("<YOUR_API_KEY>"))
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	_, err = client.RoleAssignments.Assign(context.Background(), models.RoleAssignmentCreate{
		User:             "<REVIEWER_USER_KEY>",
		Role:             "_Reviewer_",
		ResourceInstance: "transfer:transfer-1",
		Tenant:           "<TENANT_KEY>",
	})
	if err != nil {
		log.Print(err)
	}
}
```

**.NET**

```csharp
using PermitSDK;
using PermitSDK.Api;

using var permit = new Permit(new PermitClientOptions { ApiKey = "<YOUR_API_KEY>" });

await permit.RoleAssignments.AssignAsync(
    new RoleAssignmentCreate
    {
        User = "<REVIEWER_USER_KEY>",
        Role = "_Reviewer_",
        ResourceInstance = "transfer:transfer-1",
        Tenant = "<TENANT_KEY>",
    }
);
```

**Java**

```java
import io.permit.client.Permit;
import io.permit.client.model.RoleAssignmentCreate;

public class AssignReviewer {
    public static void main(String[] args) {
        try (Permit permit = Permit.builder().apiKey("<YOUR_API_KEY>").build()) {
            permit.roleAssignments().assign(
                RoleAssignmentCreate.builder("_Reviewer_", "<REVIEWER_USER_KEY>")
                    .resourceInstance("transfer:transfer-1")
                    .tenant("<TENANT_KEY>")
                    .build());
        }
    }
}
```

**Python**

```python
import asyncio

from permit import Permit

permit = Permit(token="<YOUR_API_KEY>")


async def assign_reviewer():
    await permit.api.role_assignments.assign(
        {
            "user": "<REVIEWER_USER_KEY>",
            "role": "_Reviewer_",
            "resource_instance": "transfer:transfer-1",
            "tenant": "<TENANT_KEY>",
        }
    )


asyncio.run(assign_reviewer())
```

**Ruby**

```ruby
require 'permit-sdk'

permit = Permit::Client.new(api_key: '<YOUR_API_KEY>')

permit.role_assignments.assign(
  user: '<REVIEWER_USER_KEY>',
  role: '_Reviewer_',
  resource_instance: 'transfer:transfer-1',
  tenant: '<TENANT_KEY>'
)
```

**PHP**

```php
use Permit\Model\RoleAssignmentCreate;
use Permit\Permit;

$permit = new Permit(apiKey: '<YOUR_API_KEY>');

$permit->roleAssignments()->assign(new RoleAssignmentCreate(
    '_Reviewer_',
    '<REVIEWER_USER_KEY>',
    resourceInstance: 'transfer:transfer-1',
    tenant: '<TENANT_KEY>',
));
```

**Erlang**

```erlang
{ok, Permit} = permitio:start_link(#{api_key => ~"<YOUR_API_KEY>"}),

{ok, _} = permitio_role_assignments:assign(Permit, #{
    user => ~"<REVIEWER_USER_KEY>",
    role => ~"_Reviewer_",
    resource_instance => ~"transfer:transfer-1",
    tenant => ~"<TENANT_KEY>"
}).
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
    const permit::Client client(options);

    permit::RoleAssignmentCreate reviewer("_Reviewer_", "<REVIEWER_USER_KEY>");
    reviewer.resource_instance = "transfer:transfer-1";
    reviewer.tenant = "<TENANT_KEY>";
    client.role_assignments().assign(reviewer);
  } catch (const std::exception& error) {
    std::cerr << error.what() << '\n';
    return 1;
  }
}
```

The call returns once Permit stores the role assignment. If the user, the role, or the tenant doesn't exist, the call fails with the status code from the Permit API:

- Node.js and Python raise a `PermitApiError`, and .NET and Java throw a `PermitApiException`.
- Ruby raises a `Permit::ApiError`, PHP throws a `Permit\Exception\ApiException`, and C++ throws a `permit::ApiError`.
- Go returns a `*permit.Error`, and Erlang returns `{error, #{status := Status}}`.

You can also assign the role in the Permit dashboard, in the user's **ReBAC Permissions**:

(Image: Edit user details panel in the Permit dashboard with the resource role transfer-1 and reviewer assigned under ReBAC Permissions)

The reviewer sees the request in the Approval Management element and can click **Approve** or **Deny**.

## Verify the approval flow

1. Sign in to your application as a user, and request approval in the Operation Approval element.
2. Assign a reviewer to the request's resource instance, as in Assign a reviewer to each request.
3. Sign in as the reviewer. The request appears in the Approval Management element. Click **Approve**.
4. In the Permit dashboard, open **Directory** and select the requesting user. The user has the `_Approved_` role on the resource instance, for example `transfer:transfer-1#_Approved_`.
5. If you configured a webhook for the element, your endpoint received a `POST` request whose `status` is `approved` and whose `operation_approval_details.resource_instance` is the ID that Permit assigned the request's resource instance, not the instance key you passed to `mount()`.

## Next steps

- [Approval Management element](/embeddable-uis/element/approval-management/): embed the element where reviewers approve requests.
- [Operation Approval API](/api/elements/operation_approval/): create and review operation approvals from your own interface.
- [Configure webhooks](/embeddable-uis/webhooks/#operation-approval-webhook): handle approval results in your backend.
