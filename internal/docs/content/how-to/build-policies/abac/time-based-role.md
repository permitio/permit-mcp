path: /how-to/build-policies/abac/time-based-role/
title: Time Based Role Example

# Time Based Role Example

Grant a user a role that expires at a set time, per tenant, with an attribute-based access control (ABAC) user set in Permit.io. This guide is for developers who need temporary access, such as an admin role for a support session, without removing the role assignment when the time is up.

A user set (also called a dynamic role, and `userset` in the API) is a condition set that matches users by their attributes. This page uses the term user set throughout.

## How the time-based role works

- The user has the `admin` role in a tenant, and a `time_based_groups` user attribute. Each entry in `time_based_groups` names a role, a tenant, and an expiration time.
- Each tenant has a `key` tenant attribute that stores the tenant's own key. Permit doesn't add the tenant key to the tenant attributes for you, so you set the `key` attribute when you create the tenant.
- Your application passes the current time as the `current_time` user attribute in each `permit.check()` call.
- The `temp-admin` user set matches the user when the user has the `admin` role in the tenant of the check, and an entry in `time_based_groups` has an `expires` value greater than or equal to `current_time` and a `tenant` value equal to the `key` tenant attribute.
- When the expiration time passes, the user set stops matching, and the check returns `false`.

## Prerequisites

- A [Permit.io](https://app.permit.io) account.
- A **role** with the key `admin`.
- A **resource** with the key `internal_api`, with the actions you want to grant temporarily. The check in this guide uses the `patch` action.
- Your environment API key. See [Get your API key](/overview/get-api-key/).
- A container policy decision point (PDP) running at `http://localhost:7766`. The Cloud PDP doesn't evaluate ABAC policies. See [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).
- The Permit SDK for your language. See [Use the Permit API and SDK](/overview/use-the-permit-api-and-sdk/). The steps in 2. Test the time-based role belong in one program: the client created in the first of those steps serves the later steps too. The Node.js examples use top-level `await`, so run them in an ES module.

## 1. Configure the attributes and the user set

### 1. Create the key tenant attribute

1. Open [Tenant Attributes](https://app.permit.io/user-management/tenant-settings/tenant-attributes) in the Permit dashboard.
2. Create a tenant attribute named `key` with the type String.
3. Save the attribute. You set the value for each tenant in Create the coke tenant.

(Image: Tenant Attributes settings with the key attribute)

### 2. Create the time_based_groups and current_time user attributes

1. Open [User Attributes](https://app.permit.io/user-management/tenant-settings/user-attributes).
2. Create a user attribute named `time_based_groups` with the type Object Array.
3. Create a user attribute named `current_time` with the type Number. Your application passes the `current_time` value in each check, so you don't store a value for it.
4. Save the attributes.

(Image: User Attributes settings with the time_based_groups attribute)

### 3. Create the temp-admin user set with the API

The `temp-admin` user set matches a user based on:

- The user's role in the tenant of the check (`admin`).
- The `expires` value in `time_based_groups`, compared with `current_time`.
- The `tenant` value in `time_based_groups`, compared with the `key` tenant attribute.

Create the user set with the Permit API. The URL path contains the project key `default` and the environment key `production`: replace them with your project and environment keys. Replace `<YOUR_API_KEY>` with your environment API key.

```bash
curl --location 'https://api.permit.io/v2/schema/default/production/condition_sets' \
--header 'Content-Type: application/json' \
--header 'Accept: application/json' \
--header 'Authorization: Bearer <YOUR_API_KEY>' \
--data '{
  "key": "temp-admin",
  "name": "Temporary Admin",
  "type": "userset",
  "conditions": {
    "allOf": [
      {
        "allOf": [
          { "user.roles": { "array_contains": "admin" } },
          { "user.time_based_groups": { "any_match": { "match": {
            "expires": { "greater-than-equals": { "ref": "user.current_time" } },
            "tenant": { "equals": { "ref": "tenant.key" } }
          }}}}
        ]
      }
    ]
  }
}'
```

The API responds with a JSON object for the created user set, with `"key": "temp-admin"` and `"type": "userset"`.

### 4. Grant permissions to the temp-admin user set

1. Open the [Policy Editor](https://app.permit.io/policy-editor).
2. Find the **Temporary Admin** user set, and select the `internal_api` actions it can perform, including `patch`.
3. Make sure that the `admin` role doesn't hold these actions on `internal_api` itself, for example through the [default permissions](/how-to/build-policies/policy-basics/#default-permissions). An action that the role holds doesn't expire.
4. Save your changes.

(Image: Policy Editor with actions selected for the Temporary Admin user set)

## 2. Test the time-based role

### 1. Create the coke tenant

Create a tenant with the key `coke`, and set its `key` tenant attribute to the same value. Replace `<YOUR_API_KEY>` with your environment API key.

**Node.js**

```javascript
import { Permit } from "permitio";

const permit = new Permit({
  token: "<YOUR_API_KEY>",
  pdp: "http://localhost:7766",
});

await permit.api.tenants.create({
  key: "coke",
  name: "Coke",
  attributes: {
    key: "coke",
  },
});
```

**Go**

```go
ctx := context.Background()
client, err := permit.New(
	permit.WithAPIKey("<YOUR_API_KEY>"),
	permit.WithPDPURL("http://localhost:7766"),
)
if err != nil {
	log.Fatal(err)
}
defer client.Close()

coke := models.TenantCreate{
	Key:        "coke",
	Name:       "Coke",
	Attributes: models.Attributes{"key": "coke"},
}
if _, err := client.Tenants.Create(ctx, coke); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK;
using PermitSDK.Api;

using var permit = new Permit(
    new PermitClientOptions
    {
        ApiKey = "<YOUR_API_KEY>",
        PdpUrl = new Uri("http://localhost:7766"),
    }
);

await permit.Tenants.CreateAsync(
    new TenantCreate
    {
        Key = "coke",
        Name = "Coke",
        Attributes = new Dictionary<string, object?> { ["key"] = "coke" },
    }
);
```

**Java**

```java
import io.permit.client.Permit;
import io.permit.client.model.TenantCreate;
import java.util.Map;

Permit permit = Permit.builder()
    .apiKey("<YOUR_API_KEY>")
    .pdpUrl("http://localhost:7766")
    .build();

permit.tenants().create(
    TenantCreate.builder("coke", "Coke").attributes(Map.of("key", "coke")).build());
```

**Python**

```python
from permit import Permit

permit = Permit(token="<YOUR_API_KEY>", pdp="http://localhost:7766")

await permit.api.tenants.create(
    {
        "key": "coke",
        "name": "Coke",
        "attributes": {"key": "coke"},
    }
)
```

**Ruby**

```ruby
require 'permit-sdk'

permit = Permit::Client.new(
  api_key: '<YOUR_API_KEY>',
  pdp_url: 'http://localhost:7766'
)

permit.tenants.create(key: 'coke', name: 'Coke', attributes: { key: 'coke' })
```

**PHP**

```php
use Permit\Model\TenantCreate;
use Permit\Permit;

$permit = new Permit(
    apiKey: '<YOUR_API_KEY>',
    pdpUrl: 'http://localhost:7766',
);

$permit->tenants()->create(new TenantCreate('coke', 'Coke', attributes: ['key' => 'coke']));
```

**Erlang**

```erlang
{ok, Permit} = permitio:start_link(#{
    api_key => ~"<YOUR_API_KEY>",
    pdp_url => ~"http://localhost:7766"
}).

{ok, _} = permitio_tenants:create(Permit, #{
    key => ~"coke",
    name => ~"Coke",
    attributes => #{key => ~"coke"}
}).
```

**C++**

```cpp
permit::ClientOptions options;
options.api_key = "<YOUR_API_KEY>";
options.pdp_url = "http://localhost:7766";
const permit::Client client(options);

permit::TenantCreate coke("coke", "Coke");
coke.attributes = {{"key", "coke"}};
client.tenants().create(coke);
```

To use the time-based role in a tenant that already exists, set the `key` tenant attribute with the SDK (`permit.api.tenants.update()` in Node.js), or in the dashboard. See [Define stored tenant attributes](/how-to/build-policies/abac/defining-attributes/#define-stored-tenant-attributes).

### 2. Create a user with the admin role and a time_based_groups entry

Create the user `george@test.com` with a `time_based_groups` entry for the `coke` tenant that expires one hour from now, and assign the user the `admin` role in the `coke` tenant:

**Node.js**

```javascript
const ONE_HOUR_MS = 60 * 60 * 1000;

await permit.api.users.sync({
  key: "george@test.com",
  attributes: {
    time_based_groups: [
      {
        role: "admin",
        tenant: "coke",
        expires: Date.now() + ONE_HOUR_MS,
      },
    ],
  },
});

await permit.api.users.assignRole({
  user: "george@test.com",
  role: "admin",
  tenant: "coke",
});
```

**Go**

```go
george := models.UserCreate{
	Key: "george@test.com",
	Attributes: models.Attributes{
		"time_based_groups": []map[string]any{{
			"role":    "admin",
			"tenant":  "coke",
			"expires": time.Now().Add(time.Hour).UnixMilli(),
		}},
	},
}
if _, err := client.Users.Sync(ctx, george); err != nil {
	log.Fatal(err)
}

admin := models.UserRoleCreate{Role: "admin", Tenant: "coke"}
if _, err := client.Users.AssignRole(ctx, "george@test.com", admin); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

var group = new Dictionary<string, object?>
{
    ["role"] = "admin",
    ["tenant"] = "coke",
    ["expires"] = DateTimeOffset.UtcNow.AddHours(1).ToUnixTimeMilliseconds(),
};
await permit.Users.SyncAsync(
    new UserCreate
    {
        Key = "george@test.com",
        Attributes = new Dictionary<string, object?> { ["time_based_groups"] = new[] { group } },
    }
);

await permit.Users.AssignRoleAsync(
    "george@test.com",
    new UserRoleCreate { Role = "admin", Tenant = "coke" }
);
```

**Java**

```java
import io.permit.client.model.UserCreate;
import io.permit.client.model.UserRoleCreate;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Map;

Map<String, Object> group = Map.of(
    "role", "admin",
    "tenant", "coke",
    "expires", Instant.now().plus(Duration.ofHours(1)).toEpochMilli());
permit.users().sync(
    UserCreate.builder("george@test.com")
        .attributes(Map.of("time_based_groups", List.of(group)))
        .build());

permit.users().assignRole(
    "george@test.com", UserRoleCreate.builder("admin").tenant("coke").build());
```

**Python**

```python
import time

ONE_HOUR_MS = 60 * 60 * 1000

await permit.api.users.sync(
    {
        "key": "george@test.com",
        "attributes": {
            "time_based_groups": [
                {
                    "role": "admin",
                    "tenant": "coke",
                    "expires": int(time.time() * 1000) + ONE_HOUR_MS,
                }
            ]
        },
    }
)

await permit.api.users.assign_role(
    {
        "user": "george@test.com",
        "role": "admin",
        "tenant": "coke",
    }
)
```

**Ruby**

```ruby
in_one_hour = ((Time.now + 3600).to_f * 1000).to_i

permit.users.sync(
  key: 'george@test.com',
  attributes: {
    time_based_groups: [{ role: 'admin', tenant: 'coke', expires: in_one_hour }]
  }
)

permit.users.assign_role('george@test.com', role: 'admin', tenant: 'coke')
```

**PHP**

```php
use Permit\Model\UserCreate;
use Permit\Model\UserRoleCreate;

$inOneHour = (time() + 3600) * 1000;

$permit->users()->sync(new UserCreate(
    'george@test.com',
    attributes: [
        'time_based_groups' => [
            ['role' => 'admin', 'tenant' => 'coke', 'expires' => $inOneHour],
        ],
    ],
));

$permit->users()->assignRole('george@test.com', new UserRoleCreate('admin', tenant: 'coke'));
```

**Erlang**

```erlang
InOneHour = erlang:system_time(millisecond) + 60 * 60 * 1000.

{ok, _} = permitio_users:sync(Permit, #{
    key => ~"george@test.com",
    attributes => #{
        time_based_groups => [
            #{role => ~"admin", tenant => ~"coke", expires => InOneHour}
        ]
    }
}).

{ok, _} = permitio_users:assign_role(Permit, ~"george@test.com", #{
    role => ~"admin",
    tenant => ~"coke"
}).
```

**C++**

```cpp
#include <chrono>

const auto in_one_hour = std::chrono::system_clock::now() + std::chrono::hours(1);
const auto expires =
    std::chrono::duration_cast<std::chrono::milliseconds>(in_one_hour.time_since_epoch());

const permit::JsonObject group = {
    {"role", "admin"}, {"tenant", "coke"}, {"expires", expires.count()}};
permit::UserCreate george("george@test.com");
george.attributes = {{"time_based_groups", permit::JsonArray{group}}};
client.users().sync(george);

permit::UserRoleCreate admin("admin");
admin.tenant = "coke";
client.users().assign_role("george@test.com", admin);
```

> **Info: Time format**
>
> `expires` is a Unix timestamp in milliseconds, the format that `Date.now()` returns in JavaScript. Pass `current_time` in `permit.check()` in the same format. Both values must be numbers in milliseconds.

### 3. Run permit.check() with the current time

Run a check for `george@test.com` in the `coke` tenant. The resource `type` is the key of your resource (`internal_api`). The call passes the current time as the `current_time` user attribute:

**Node.js**

```javascript
const permitted = await permit.check(
  // User object
  {
    key: "george@test.com",
    attributes: {
      current_time: Date.now(),
    },
  },
  // Action
  "patch",
  // Resource
  {
    type: "internal_api",
    tenant: "coke",
  }
);
```

**Go**

```go
permitted, err := client.Check(ctx,
	permit.User{
		Key:        "george@test.com",
		Attributes: map[string]any{"current_time": time.Now().UnixMilli()},
	},
	"patch",
	permit.Resource{Type: "internal_api", Tenant: "coke"},
)
if err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK;

var user = new User("george@test.com")
{
    Attributes = new Dictionary<string, object?>
    {
        ["current_time"] = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
    },
};
var internalApi = new Resource("internal_api") { Tenant = "coke" };
bool permitted = await permit.CheckAsync(user, "patch", internalApi);
```

**Java**

```java
import io.permit.client.Resource;
import io.permit.client.User;
import java.util.Map;

User user = User.of("george@test.com")
    .withAttributes(Map.of("current_time", System.currentTimeMillis()));
Resource internalApi = Resource.of("internal_api").inTenant("coke");
boolean permitted = permit.check(user, "patch", internalApi);
```

**Python**

```python
import time

user = {
    "key": "george@test.com",
    "attributes": {"current_time": int(time.time() * 1000)},
}
internal_api = {"type": "internal_api", "tenant": "coke"}
permitted = await permit.check(user, "patch", internal_api)
```

**Ruby**

```ruby
user = {
  key: 'george@test.com',
  attributes: { current_time: (Time.now.to_f * 1000).to_i }
}
internal_api = { type: 'internal_api', tenant: 'coke' }
permitted = permit.check(user, 'patch', internal_api)
```

**PHP**

```php
use Permit\CheckResource;
use Permit\CheckUser;

$user = new CheckUser('george@test.com', attributes: ['current_time' => time() * 1000]);
$internalApi = new CheckResource('internal_api', tenant: 'coke');
$permitted = $permit->check($user, 'patch', $internalApi);
```

**Erlang**

```erlang
User = #{
    key => ~"george@test.com",
    attributes => #{current_time => erlang:system_time(millisecond)}
}.
InternalApi = #{type => ~"internal_api", tenant => ~"coke"}.
{ok, Permitted} = permitio:check(Permit, User, ~"patch", InternalApi).
```

**C++**

```cpp
#include <chrono>

const auto now = std::chrono::duration_cast<std::chrono::milliseconds>(
    std::chrono::system_clock::now().time_since_epoch());

permit::User user("george@test.com");
user.attributes = {{"current_time", now.count()}};

permit::Resource internal_api("internal_api");
internal_api.tenant = "coke";

const bool permitted = client.check(user, "patch", internal_api);
```

`permitted` is `true`, because the `coke` entry of `time_based_groups` expires one hour after you created the user.

### 4. Verify that the role expires

Set the `expires` value of the `coke` entry to a time in the past, then run the same check again:

**Node.js**

```javascript
await permit.api.users.update("george@test.com", {
  attributes: {
    time_based_groups: [
      {
        role: "admin",
        tenant: "coke",
        expires: Date.now() - 1000,
      },
    ],
  },
});
```

**Go**

```go
expired := models.UserUpdate{
	Attributes: models.Some(models.Attributes{
		"time_based_groups": []map[string]any{{
			"role":    "admin",
			"tenant":  "coke",
			"expires": time.Now().Add(-time.Second).UnixMilli(),
		}},
	}),
}
if _, err := client.Users.Update(ctx, "george@test.com", expired); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

var expired = new Dictionary<string, object?>
{
    ["role"] = "admin",
    ["tenant"] = "coke",
    ["expires"] = DateTimeOffset.UtcNow.AddSeconds(-1).ToUnixTimeMilliseconds(),
};
await permit.Users.UpdateAsync(
    "george@test.com",
    new UserUpdate
    {
        Attributes = new Dictionary<string, object?> { ["time_based_groups"] = new[] { expired } },
    }
);
```

**Java**

```java
import io.permit.client.model.UserUpdate;
import java.time.Instant;
import java.util.List;
import java.util.Map;

Map<String, Object> expired = Map.of(
    "role", "admin",
    "tenant", "coke",
    "expires", Instant.now().minusSeconds(1).toEpochMilli());
permit.users().update(
    "george@test.com",
    UserUpdate.builder()
        .attributes(Map.of("time_based_groups", List.of(expired)))
        .build());
```

**Python**

```python
import time

await permit.api.users.update(
    "george@test.com",
    {
        "attributes": {
            "time_based_groups": [
                {
                    "role": "admin",
                    "tenant": "coke",
                    "expires": int(time.time() * 1000) - 1000,
                }
            ]
        }
    },
)
```

**Ruby**

```ruby
one_second_ago = ((Time.now - 1).to_f * 1000).to_i

permit.users.update(
  'george@test.com',
  attributes: {
    time_based_groups: [{ role: 'admin', tenant: 'coke', expires: one_second_ago }]
  }
)
```

**PHP**

```php
use Permit\Model\UserUpdate;

$oneSecondAgo = (time() - 1) * 1000;

$permit->users()->update('george@test.com', new UserUpdate(
    attributes: [
        'time_based_groups' => [
            ['role' => 'admin', 'tenant' => 'coke', 'expires' => $oneSecondAgo],
        ],
    ],
));
```

**Erlang**

```erlang
OneSecondAgo = erlang:system_time(millisecond) - 1000.

{ok, _} = permitio_users:update(Permit, ~"george@test.com", #{
    attributes => #{
        time_based_groups => [
            #{role => ~"admin", tenant => ~"coke", expires => OneSecondAgo}
        ]
    }
}).
```

**C++**

```cpp
#include <chrono>

const auto one_second_ago = std::chrono::system_clock::now() - std::chrono::seconds(1);
const auto past =
    std::chrono::duration_cast<std::chrono::milliseconds>(one_second_ago.time_since_epoch());

const permit::JsonObject expired = {
    {"role", "admin"}, {"tenant", "coke"}, {"expires", past.count()}};
permit::UserUpdate update;
update.attributes = permit::JsonObject{{"time_based_groups", permit::JsonArray{expired}}};
client.users().update("george@test.com", update);
```

After the PDP receives the updated user data, the check returns `false`. Read the clock again for `current_time` when you repeat the check: an old value can be earlier than the new `expires`. In the same program, use new variable names for the second check.

The following table lists the results of the check:

| Condition at check time | Result |
| --- | --- |
| The `coke` entry's `expires` is later than `current_time` | `true` |
| The `coke` entry's `expires` is earlier than `current_time` | `false` |
| The user has no `time_based_groups` entry for the tenant of the check | `false` |
| The tenant of the check has no `key` tenant attribute | `false` |
| The check passes no `current_time` | `false` |

> **Tip: Set expiration times from your application**
>
> When you grant temporary access in production, update `time_based_groups` with the Permit API, and set `expires` to the current time plus the access duration.

## Next steps

- [Defining attributes](/how-to/build-policies/abac/defining-attributes/): store user and tenant attributes, or pass them in the check.
- [ABAC condition operators](/api/working-with-abac/operators/): the operators the user set uses, including `any_match`.
- [ABAC design patterns](/how-to/build-policies/abac/patterns/): ownership, groups, and custom Rego attributes.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/): all check options.
