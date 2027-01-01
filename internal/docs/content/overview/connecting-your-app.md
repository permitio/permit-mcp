path: /overview/connecting-your-app/
title: Connect your app and run your first permission check

# Connect your app and run your first permission check

Connect an application to Permit.io and call `permit.check()` to allow or deny a request based on the user's role. This tutorial is for backend developers who have a Permit.io policy and want to enforce the policy from code. At the end, you have a running demo application that returns an allow or deny result for each request, and the check appears in the Permit audit log.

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

## 3. Install the SDK and check permissions

Select your language to install the SDK, connect to your PDP, and run a permission check. For [Kotlin](/sdk/kotlin/quickstart-kotlin/), use the Java SDK.

**NodeJS**

### Install and initialize the Node.js SDK

Install the `permitio` package, import the `Permit` class, and create a `Permit` client that connects to your PDP. The SDK needs Node.js 22.13.0 or later. A TypeScript project needs TypeScript 5.3 or later.

1. Install the Permit.io Node.js SDK:

```bash
npm install permitio
```

2. Import the `Permit` class with an ES module `import` or a CommonJS `require`:

**Import**

```js
import { Permit } from "permitio";
```

**Require**

```js
const { Permit } = require("permitio");
```

3. Set the `PERMIT_API_KEY` environment variable to your environment API key. Create a `Permit` client with the URL of your PDP.

```js
const permit = new Permit({
  token: process.env.PERMIT_API_KEY,
  pdp: "http://localhost:7766",
});
```

| Option | Description |
| --- | --- |
| `token` | Your environment API key. |
| `pdp` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. |
| `log.level` | The SDK log level, for example `"debug"`. Defaults to `"warn"`. |
| `throwOnError` | Defaults to `true`, which makes `permit.check()` throw when the PDP request fails. Set to `false` to make `permit.check()` return `false` instead. |

For every option and its default, see [Configure the Node.js SDK](/sdk/nodejs/configuration/).

### Check permissions with the Node.js SDK

Call `permit.check()` with three arguments. `permit.check()` returns a promise that resolves to `true` when the policy allows the action, and `false` when it doesn't. If the PDP can't be reached or answers with an error, `permit.check()` throws a `PermitConnectionError`. Catch the error and don't allow the action. See [Node.js SDK errors](/sdk/nodejs/configuration/#errors).

| Argument | Description |
| --- | --- |
| `user` | The key that identifies the user in Permit, typically the user ID from your authentication provider. To pass attributes, use an object with `key` and `attributes`. |
| `action` | The action key, for example `create`. |
| `resource` | The resource type key, for example `document`, or an object with `type`, `tenant`, and `attributes`. |

This example checks whether the user `john@permit.io` can `create` a `document`. Run it in an ES module or put the call inside an `async` function in CommonJS.

```js
const permitted = await permit.check("john@permit.io", "create", "document");
if (permitted) {
  console.log("John is PERMITTED to create a document");
} else {
  console.log("John is NOT PERMITTED to create a document");
}
```

If `john@permit.io` exists in your environment and has a role that grants `create` on `document`, the example prints `John is PERMITTED to create a document`. Otherwise, the example prints `John is NOT PERMITTED to create a document`. To add users and assign roles, see [Sync users](/how-to/sync-users/).

#### Check a permission in a specific tenant

In a multi-tenant application, pass the tenant key in the `tenant` field of the resource object. To look up the keys of your tenants, call the [list tenants API](https://api.permit.io/v2/redoc#tag/Tenants/operation/list_tenants).

This example checks whether `john@permit.io` can `read` documents in the `awesome_inc` tenant:

```js
const permitted = await permit.check(
  // the key of the user
  "john@permit.io",
  // the action
  "read",
  {
    type: "document",
    tenant: "awesome_inc",
  }
);
```

> **Note: Where checks run and where user data is stored**
>
> `permit.check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you create in the dashboard or sync through the Permit API are stored in the Permit control plane.

### Check ABAC permissions with the Node.js SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass the user and the resource as objects with just-in-time attributes, which you pass in the check call. In this example, replace `check@permit.io`, `action`, `resource`, and `tenant` with a user key, action key, resource key, and tenant key from your environment:

```js
const permitted = await permit.check(
  // the user object
  {
    // the user key
    key: "check@permit.io",
    // just-in-time attributes on the user
    attributes: {
      location: "England",
      department: "Engineering",
    },
  },
  // the action the user is trying to do
  "action",
  // Resource
  {
    // the type of the resource (the resource key)
    type: "resource",
    // just-in-time attributes on the resource
    attributes: {
      hasApproval: "true",
    },
    // the tenant the resource belong to
    tenant: "tenant",
  }
);
```

For more check options, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

### Run a full Node.js example app

This single-file Express app runs a permission check on each request to `http://localhost:4000`.

1. In a new project directory, install the `permitio` and `express` packages with `npm install permitio express`.
2. Save the following CommonJS code as `app.cjs`.
3. Set `PERMIT_API_KEY` in the shell that runs the app and replace `[A_USER_ID]` with the key of a user in your environment.

```js
const { Permit } = require("permitio");

const express = require("express");
const app = express();
const port = 4000;

const permit = new Permit({
  pdp: "http://localhost:7766",
  token: process.env.PERMIT_API_KEY,
});

// You can open http://localhost:4000 to invoke this http
// endpoint, and see the outcome of the permission check.
app.get("/", async (req, res) => {
  // Example user object
  // You would usually get the user from your authentication layer (e.g. Auth0, Cognito, etc) via a JWT token or a database.
  const user = {
    key: "[A_USER_ID]",
    firstName: "John",
    lastName: "Smith",
    email: "john@permit.io",
  };

  // check for permissions to a resource and action (in this example, create a document)
  let permitted;
  try {
    permitted = await permit.check(user.key, "create", "document");
  } catch (error) {
    // the check failed, so there is no decision: don't allow the action
    console.error("Permission check failed:", error);
    res.status(500).send("Permission check failed");
    return;
  }

  if (permitted) {
    res.status(200).send(`${user.firstName} ${user.lastName} is PERMITTED to create document!`);
  } else {
    res.status(403).send(`${user.firstName} ${user.lastName} is NOT PERMITTED to create document!`);
  }
});

app.listen(port, () => {
  console.log(`Example app listening at http://localhost:${port}`);
});
```

4. Run `node app.cjs`. The terminal prints `Example app listening at http://localhost:4000`.
5. Open `http://localhost:4000` in a browser.

If the user's role grants `create` on `document`, the page returns HTTP `200` with `John Smith is PERMITTED to create document!`. Otherwise, the page returns HTTP `403` with `John Smith is NOT PERMITTED to create document!`. If the PDP can't be reached or answers with an error, the page returns HTTP `500` with `Permission check failed`.

**Golang**

### Install and initialize the Go SDK

The Go SDK is the module `github.com/permitio/permit-golang/v2`, and its package name is `permit`. The SDK needs Go 1.26.0 or later. Add the module to your application, then create a client that connects to your PDP.

If your code imports packages under `github.com/permitio/permit-golang/pkg/`, your code uses version 1 of the SDK. See [Upgrade the Go SDK from v1 to v2](/sdk/golang/upgrade-from-v1/).

1. Install the Permit.io Go SDK in the directory of your Go module. In an empty directory, run `go mod init example.com/permit-quickstart` first.

```bash
go get github.com/permitio/permit-golang/v2
```

2. Set the `PERMIT_API_KEY` environment variable, which the SDK reads. Replace `<YOUR_API_KEY>` with your environment API key:

```bash
export PERMIT_API_KEY='<YOUR_API_KEY>'
```

3. Save the following code as `main.go`. `permit.New()` creates the client, and `permit.WithPDPURL()` sets the URL of your PDP:

```go
package main

import (
	"fmt"
	"log"

	"github.com/permitio/permit-golang/v2"
)

func main() {
	client, err := permit.New(
		// For the Cloud PDP, use "https://cloudpdp.api.permit.io".
		permit.WithPDPURL("http://localhost:7766"),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	fmt.Println(client)
}
```

4. Run `go run main.go`. The program prints the settings of the client, with `[REDACTED]` in place of the API key. `permit.New()` sends no request, so the output doesn't confirm that the API key or the PDP works.

| Option | Environment variable | Default |
| --- | --- | --- |
| `permit.WithAPIKey(key)` | `PERMIT_API_KEY` | None. `permit.New()` returns an error without an API key. |
| `permit.WithPDPURL(url)` | `PERMIT_PDP_URL` | `http://localhost:7766`, a container PDP on your machine |
| `permit.WithTimeout(duration)` | None | 30 seconds for each call, including its retries |

For every option, see [Configure the Go SDK](/sdk/golang/configuration/). A client is safe for concurrent use, so create one client and share it.

### Sync a user and assign a role with the Go SDK

A check needs a user with a role. `client.Users.Sync()` creates the user, or updates the user when the key exists, and adds the roles in `RoleAssignments`. This example gives `john@permit.io` the `viewer` role in the `default` tenant. Replace `viewer` with the key of a role in your policy.

Run the following snippets inside a function that returns an `error`. Pass it the `client` from Install and initialize the Go SDK and a `ctx` of type `context.Context`. Import `github.com/permitio/permit-golang/v2/models` for the sync call. For a complete program, see Run a full Go example app.

```go
synced, err := client.Users.Sync(ctx, models.UserCreate{
	Key:       "john@permit.io",
	Email:     "john@permit.io",
	FirstName: "John",
	LastName:  "Smith",
	RoleAssignments: []models.UserRoleCreate{
		{Role: "viewer", Tenant: "default"},
	},
})
if err != nil {
	return err
}
fmt.Println(synced.User.Key, "created:", synced.Created)
```

A create response prints `john@permit.io created: true`. If the user already exists, the update prints `john@permit.io created: false`. The user key is typically the user ID from your authentication provider.

### Check permissions with the Go SDK

Call `client.Check()` with a context, a user, an action, and a resource. `client.Check()` returns `true` when the policy allows the action and `false` when the policy denies the action. When the check fails, for example because the PDP doesn't answer, `client.Check()` returns an error. Don't allow the action in that case.

| Argument | Description |
| --- | --- |
| `ctx` | A `context.Context`. In an HTTP handler, pass `r.Context()`. |
| `user` | A `permit.User`. `Key` is required. |
| `action` | The action key, for example `"read"`. |
| `resource` | A `permit.Resource`. `Type`, the resource key from your policy, is required. Set `Key` to check one resource instance. |

This example checks whether `john@permit.io` can `read` a `document`:

```go
allowed, err := client.Check(ctx,
	permit.User{Key: "john@permit.io"},
	"read",
	permit.Resource{Type: "document"},
)
if err != nil {
	return err
}
if allowed {
	fmt.Println("John is PERMITTED to read a document")
} else {
	fmt.Println("John is NOT PERMITTED to read a document")
}
```

If the role of `john@permit.io` grants `read` on `document`, the example prints `John is PERMITTED to read a document`. Otherwise, the example prints `John is NOT PERMITTED to read a document`.

> **Note: A check right after a sync**
>
> A PDP gets each change from Permit after the write returns, so a check right after `client.Users.Sync()` can still return `false`. To make a write wait until a container PDP has the change, see [Send consistent updates through the PDP](/how-to/manage-data/local-facts-uploader/).

#### Check a permission in a specific tenant

In a multi-tenant application, set the tenant key in the `Tenant` field of the resource. A check of a resource without `Tenant` uses the `default` tenant. This example checks whether `john@permit.io` can `read` documents in the `awesome-inc` tenant:

```go
allowed, err := client.Check(ctx,
	permit.User{Key: "john@permit.io"},
	"read",
	permit.Resource{Type: "document", Tenant: "awesome-inc"},
)
if err != nil {
	return err
}
fmt.Println("allowed in awesome-inc:", allowed)
```

With a role-based policy, the example prints `allowed in awesome-inc: true` when `john@permit.io` has a role in `awesome-inc` that grants `read` on `document`. To look up the keys of your tenants, see [List tenants with the Go SDK](/sdk/golang/tenant/List/).

> **Note: Where checks run and where user data is stored**
>
> `client.Check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you create in the dashboard or sync through the Permit API are stored in the Permit control plane.

### Check ABAC permissions with the Go SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, set just-in-time attributes, which you pass in the check call, in the `Attributes` field of the user or the resource. `Attributes` is a `map[string]any` that holds strings, numbers, booleans, lists, and nested maps. Replace the attributes in this example with attributes from your policy:

```go
allowed, err := client.Check(ctx,
	permit.User{
		Key:        "john@permit.io",
		Attributes: map[string]any{"department": "engineering"},
	},
	"create",
	permit.Resource{
		Type:       "document",
		Tenant:     "default",
		Attributes: map[string]any{"hasApproval": true},
	},
)
if err != nil {
	return err
}
fmt.Println("allowed with these attributes:", allowed)
```

For more check options, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

### Run a full Go example app

This single-file Go app syncs a user, then runs a permission check on each request to `http://localhost:4000`. The app needs only the Go standard library and the Permit SDK.

1. In a Go module, install the SDK with `go get github.com/permitio/permit-golang/v2`.
2. Save the following code as `main.go`.
3. Replace `viewer` with the key of a role in your policy, and `document` and `read` with a resource and an action that the role grants.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/permitio/permit-golang/v2"
	"github.com/permitio/permit-golang/v2/models"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	// permit.New reads the API key from the PERMIT_API_KEY environment variable.
	client, err := permit.New(permit.WithPDPURL("http://localhost:7766"))
	if err != nil {
		return err
	}
	defer client.Close()

	// Create or update the user, and assign a role in the default tenant.
	_, err = client.Users.Sync(ctx, models.UserCreate{
		Key:             "john@permit.io",
		RoleAssignments: []models.UserRoleCreate{{Role: "viewer", Tenant: "default"}},
	})
	if err != nil {
		return err
	}

	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		// In your application, take the user key from the authenticated session.
		user := permit.User{Key: "john@permit.io"}
		allowed, err := client.Check(r.Context(), user, "read", permit.Resource{Type: "document"})
		switch {
		case err != nil:
			// The check failed, so there is no decision: don't allow the action.
			log.Println("permission check failed:", err)
			http.Error(w, "Permission check failed", http.StatusInternalServerError)
		case allowed:
			fmt.Fprintln(w, user.Key, "is PERMITTED to read document!")
		default:
			http.Error(w, user.Key+" is NOT PERMITTED to read document!", http.StatusForbidden)
		}
	})

	fmt.Println("Listening on http://localhost:4000")
	return http.ListenAndServe("localhost:4000", nil)
}
```

4. Set your environment API key with `export PERMIT_API_KEY='<YOUR_API_KEY>'`, and run `go run main.go`. The terminal prints `Listening on http://localhost:4000`.
5. Open `http://localhost:4000` in a browser.

| Response | Meaning |
| --- | --- |
| HTTP `200` with `john@permit.io is PERMITTED to read document!` | The user's role grants `read` on `document`. |
| HTTP `403` with `john@permit.io is NOT PERMITTED to read document!` | The policy denies the action. If you opened the page right after the app started, the PDP might not have the role assignment yet. Reload the page. |
| HTTP `500` with `Permission check failed` | The PDP doesn't answer or returns an error. The terminal shows the error. See [Handle errors and retries in the Go SDK](/sdk/golang/errors-and-retries/). |

### Explore the Go example repository

The example repository requires Go 1.27 or later. The [go-quickstart example](https://github.com/permitio/examples/tree/main/go-quickstart) in the permitio/examples repository holds a Go blog API that checks every route with the SDK (RBAC roles, an ABAC rule on the blog's author, user sync), the Terraform configuration that creates its policy, and a Docker Compose setup with a local PDP. Its README has the run steps.

**.NET**

### Install and initialize the .NET SDK

The .NET SDK is the [`Permit` package on NuGet](https://www.nuget.org/packages/Permit), and its namespace is `PermitSDK`. The SDK needs .NET 10 or later.

If your code calls `permit.Check()` or `permit.Api`, your code uses version 1 of the SDK. See [Upgrade the .NET SDK from v1 to v2](/sdk/dotnet/upgrade-from-v1/).

1. Create a console project and add the package:

   ```bash
   dotnet new console -n PermitDemo
   cd PermitDemo
   dotnet add package Permit
   ```
2. Set the `PERMIT_API_KEY` environment variable, which the SDK reads. Replace `<YOUR_API_KEY>` with your environment API key:

   ```bash
   export PERMIT_API_KEY='<YOUR_API_KEY>'
   ```

   In PowerShell, run `$env:PERMIT_API_KEY = '<YOUR_API_KEY>'` instead.
3. If your PDP isn't at `http://localhost:7766`, set `PERMIT_PDP_URL` to its URL. For the Cloud PDP, set it to `https://cloudpdp.api.permit.io`.
4. Replace the contents of `Program.cs` with this code. `Permit.FromEnvironment()` creates the client from the environment variables, and `CheckAsync()` asks the PDP for a decision:

   ```csharp
   using PermitSDK;

   using var permit = Permit.FromEnvironment();

   bool allowed = await permit.CheckAsync("john@permit.io", "read", "document");
   Console.WriteLine(allowed ? "Allowed" : "Denied");
   ```
5. Run the program:

   ```bash
   dotnet run
   ```

The program prints `Allowed` when `john@permit.io` has a role in the `default` tenant that grants `read` on `document`. Otherwise it prints `Denied`. The next section gives the user a role.

To set the API key and the URL in code, for example from your secret manager, pass a `PermitClientOptions`:

| Option | Environment variable | Default |
| --- | --- | --- |
| `ApiKey` | `PERMIT_API_KEY` | None. The client throws an `ArgumentException` without an API key. |
| `PdpUrl` | `PERMIT_PDP_URL` | `http://localhost:7766`, a container PDP on your machine |
| `Timeout` | None | 30 seconds for each call, including its retries |

For every option, see [Configure the .NET SDK](/sdk/dotnet/configuration/). A client is safe for concurrent use and holds the connections, so create one client for the whole application.

### Sync a user and assign a role with the .NET SDK

A check needs a user with a role. `permit.Users.SyncAsync()` creates the user, or updates the user when the key exists, and adds the roles in `RoleAssignments`. This example gives `john@permit.io` the `viewer` role in the `default` tenant. Replace `viewer` with the key of a role in your policy.

The snippets in the next sections use the `permit` client from Install and initialize the .NET SDK. Put them in `Program.cs` after the line that creates the client, and the `using` lines at the top of the file.

```csharp
using PermitSDK.Api;

var synced = await permit.Users.SyncAsync(
    new UserCreate
    {
        Key = "john@permit.io",
        Email = "john@permit.io",
        FirstName = "John",
        LastName = "Smith",
        RoleAssignments = [new UserRoleCreate { Role = "viewer", Tenant = "default" }],
    }
);
Console.WriteLine($"{synced.User.Key} created: {synced.Created}");
```

For a user that doesn't exist, the example prints `john@permit.io created: True`. For a user that exists, it prints `john@permit.io created: False`. The user key is typically the user ID from your authentication provider.

### Check permissions with the .NET SDK

Call `permit.CheckAsync()` with a user, an action, and a resource. `CheckAsync()` returns `true` when the policy allows the action and `false` when the policy denies the action. When the check fails, for example because the PDP doesn't answer, `CheckAsync()` throws a `PermitException`. Don't allow the action in that case.

| Argument | Description |
| --- | --- |
| `user` | The user key, or a `User` with attributes. |
| `action` | The action key, for example `"read"`. |
| `resource` | The resource type, such as `"document"`, or one resource instance, such as `"document:report-7"`. Pass a `Resource` to set the tenant or attributes. |
| `context` | Optional. Values that [custom policy code](/integrations/gitops/custom_policy/) can read. This code needs a container PDP. |
| `cancellationToken` | Optional. Ends the call. In ASP.NET Core, pass the token of the request. |

This example checks whether `john@permit.io` can `read` a `document`, and denies the action when the check fails:

```csharp
using PermitSDK;

bool allowed;
try
{
    allowed = await permit.CheckAsync("john@permit.io", "read", "document");
}
catch (PermitException error)
{
    // The check failed, so there is no decision: don't allow the action.
    Console.Error.WriteLine(error.Message);
    allowed = false;
}
Console.WriteLine($"John is {(allowed ? "PERMITTED" : "NOT PERMITTED")} to read a document");
```

If the role of `john@permit.io` grants `read` on `document`, the example prints `John is PERMITTED to read a document`. For the exceptions and what each one means, see [Handle errors and retries in the .NET SDK](/sdk/dotnet/errors-and-retries/).

> **Note: A check right after a sync**
>
> A PDP gets each change from Permit after the write returns, so a check right after `permit.Users.SyncAsync()` can still return `false`. To make a write wait until a container PDP has the change, see [Send consistent updates through the PDP](/how-to/manage-data/local-facts-uploader/).

#### Check a permission in a specific tenant

In a multi-tenant application, set the tenant key in the `Tenant` property of the resource. A check of a resource without `Tenant` uses the `default` tenant. This example checks whether `john@permit.io` can `read` one document in the `acme` tenant:

```csharp
using PermitSDK;

var report = new Resource("document") { Key = "report-7", Tenant = "acme" };
bool canRead = await permit.CheckAsync("john@permit.io", "read", report);
Console.WriteLine($"allowed in acme: {canRead}");
```

With a role-based policy, the example prints `allowed in acme: True` when `john@permit.io` has a role in `acme` that grants `read` on `document`. Take the tenant from your own data, not from the request of the user.

> **Note: Where checks run and where user data is stored**
>
> `permit.CheckAsync()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you create in the dashboard or sync through the Permit API are stored in the Permit control plane.

### Check ABAC permissions with the .NET SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/).

ABAC policies need a container PDP. The Cloud PDP evaluates neither ABAC policies nor custom policy code, and no call throws because of that. A check there denies what only they allow, and allows what only your code forbids.

To check an ABAC policy, set just-in-time attributes, which you pass in the check call, in the `Attributes` property of the user or the resource. Replace the attributes in this example with attributes from your policy:

```csharp
using PermitSDK;

var engineer = new User("john@permit.io")
{
    Attributes = new Dictionary<string, object?> { ["department"] = "Engineering" },
};
var approved = new Resource("document")
{
    Tenant = "default",
    Attributes = new Dictionary<string, object?> { ["hasApproval"] = true },
};
bool canCreate = await permit.CheckAsync(engineer, "create", approved);
Console.WriteLine($"allowed with these attributes: {canCreate}");
```

An attribute value can be text, a number, a Boolean, `null`, a list, a dictionary with text keys, a `Guid`, or a `DateTimeOffset`. Convert other values first. A `DateTime`, for example, throws an `ArgumentException`.

Permit uses the names `roles` and `tenants` itself. Don't use them for attributes of a user, and pass on only those claims of a login that your rules need. Permit uses the name `type` itself. Don't use it for an attribute of a resource.

For more check options, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

### Run a full .NET example app

This ASP.NET Core app syncs a user, then runs a permission check on each request to `http://localhost:4000`.

1. Create a web project and add the package:

   ```bash
   dotnet new web -n PermitWebDemo
   cd PermitWebDemo
   dotnet add package Permit
   ```
2. Replace the contents of `Program.cs` with this code. Replace `viewer` with the key of a role in your policy, and `document` and `read` with a resource and an action that the role grants. The application creates one client, which every request uses:

   **Program.cs**

   ```csharp
   using PermitSDK;
   using PermitSDK.Api;

   var builder = WebApplication.CreateBuilder(args);
   builder.Services.AddSingleton(services =>
       Permit.FromEnvironment(services.GetRequiredService<ILoggerFactory>())
   );
   var app = builder.Build();

   // Create or update the user, and assign a role in the default tenant.
   var viewer = new UserRoleCreate { Role = "viewer", Tenant = "default" };
   await app.Services.GetRequiredService<Permit>()
       .Users.SyncAsync(new UserCreate { Key = "john@permit.io", RoleAssignments = [viewer] });
   ```
3. Add the route that checks the permission:

   **Program.cs**

   ```csharp
   app.MapGet("/", async (Permit permit, ILogger<Program> logger, CancellationToken stop) =>
   {
       // In your application, take the user key from the authenticated session.
       const string user = "john@permit.io";
       try
       {
           return await permit.CheckAsync(user, "read", "document", cancellationToken: stop)
               ? Results.Text($"{user} is PERMITTED to read document!")
               : Results.Text($"{user} is NOT PERMITTED to read document!", statusCode: 403);
       }
       catch (PermitException error)
       {
           // The check failed, so there is no decision: don't allow the action.
           logger.LogError(error, "The permission check failed");
           return Results.Text("Permission check failed", statusCode: 503);
       }
   });

   app.Run("http://localhost:4000");
   ```
4. Set `PERMIT_API_KEY` to your environment API key, as in Install and initialize the .NET SDK, and run `dotnet run`. The terminal prints `Now listening on: http://localhost:4000`.
5. Open `http://localhost:4000` in a browser.

| Response | Meaning |
| --- | --- |
| HTTP `200` with `john@permit.io is PERMITTED to read document!` | The user's role grants `read` on `document`. |
| HTTP `403` with `john@permit.io is NOT PERMITTED to read document!` | The policy denies the action. If you opened the page right after the app started, the PDP might not have the role assignment yet. Reload the page. |
| HTTP `503` with `Permission check failed` | The PDP doesn't answer or returns an error. The terminal shows the error. See [Handle errors and retries in the .NET SDK](/sdk/dotnet/errors-and-retries/). |

To protect many routes with one authorization handler, see [Enforce permissions in ASP.NET Core](/sdk/dotnet/aspnet-core/).

**Java**

### Install and initialize the Java SDK

Add the `io.permit:permit-java` dependency, create a `Permit` client that connects to your PDP, and sync a user. The SDK needs Java 17 or later.

If your application uses version 2 of the SDK, `io.permit:permit-sdk-java`, see [Upgrade the Java SDK to version 3](/sdk/java/upgrade-from-v2/). Version 2 is deprecated and gets no more fixes.

1. Add the Permit.io Java SDK to your project. The SDK is in the Maven repository `https://maven.permit.io`, and its dependency is on Maven Central, so your build needs both repositories. The examples pin version `3.1.0`. To use a later version, check the [permit-java releases](https://github.com/permitio/permit-java/releases).

**Maven**

For **[Maven](https://maven.apache.org/)** projects, add the repositories and the dependency to your `pom.xml`. Maven asks the repositories in this order, so keep Maven Central first:

```xml
<repositories>
  <repository>
    <id>central</id>
    <url>https://repo.maven.apache.org/maven2</url>
    <snapshots>
      <enabled>false</enabled>
    </snapshots>
  </repository>
  <repository>
    <id>permit</id>
    <url>https://maven.permit.io</url>
  </repository>
</repositories>

<dependencies>
  <dependency>
    <groupId>io.permit</groupId>
    <artifactId>permit-java</artifactId>
    <version>3.1.0</version>
  </dependency>
</dependencies>
```

**Gradle**

For **[Gradle](https://gradle.org/)** projects, add the repository and the dependency to your `build.gradle`:

```groovy
repositories {
  mavenCentral()
  maven {
    url = uri('https://maven.permit.io')
    content { includeGroup('io.permit') }
  }
}

dependencies {
  // ...

  implementation 'io.permit:permit-java:3.1.0'
}
```

If your `settings.gradle` declares the repositories in `dependencyResolutionManagement`, add the `maven` block there instead.

If your builds download through a repository manager, such as Artifactory or Nexus Repository, add `https://maven.permit.io` to it as a remote repository.

2. Set the `PERMIT_API_KEY` environment variable to your environment API key. Create a `Permit` client and pass your PDP URL to `pdpUrl()`.

```java
import io.permit.client.Permit;

// reads the API key from the PERMIT_API_KEY environment variable
Permit permit = Permit.builder()
    .pdpUrl("http://localhost:7766")
    .build();
```

Create one client for your application, and call `permit.close()` when the application stops. Many threads can use the client at the same time.

| Builder method | Description |
| --- | --- |
| `apiKey()` | Your environment API key. Without this setting, the client reads `PERMIT_API_KEY`. If both are missing, `build()` throws an `IllegalArgumentException`. |
| `pdpUrl()` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. Without this setting, the client reads `PERMIT_PDP_URL`, and then uses `http://localhost:7766`. |

For timeouts, retries, and the other settings, see [Configure the Java SDK](/sdk/java/configuration/).

3. Sync a test user and assign a role. Use a test environment with a [`document` resource](/sdk/java/resource/create/) and an [`admin` role](/sdk/java/role/create/) that grants `document:create`. Replace `[A_UNIQUE_USER_ID]` with the test user's key.

In your app, call `permit.users().sync()` after you authenticate the user. Assign roles only from trusted application logic.

```java
import io.permit.client.UserSyncResult;
import io.permit.client.model.UserCreate;
import io.permit.client.model.UserRead;
import io.permit.client.model.UserRoleCreate;
import java.util.Map;

// Syncing the user to the permission system
UserSyncResult response = permit.users().sync(
    UserCreate.builder("[A_UNIQUE_USER_ID]")
        .email("john@example.com") // optional
        .firstName("John") // optional
        .lastName("Smith") // optional
        // optional - save the user attributes in permit so that they are
        // automatically available as ABAC attributes in permit.check()
        .attributes(Map.of("age", 20, "subscription", "pro"))
        .build());

// the response object contains the user, and whether or not the user was created
UserRead user = response.user();
boolean wasCreated = response.created();

// assign the `admin` role to the user in the `default` tenant
permit.users().assignRole(
    user.key(),
    UserRoleCreate.builder("admin").tenant("default").build());
```

[`permit.users().sync()`](/sdk/java/user/sync/) returns a `UserSyncResult`. `user()` returns the user, and `created()` returns `true` if Permit created the user. [`permit.users().assignRole()`](/sdk/java/role/assign-role/) takes the user key and a `UserRoleCreate` with the role key and the tenant key.

### Check permissions with the Java SDK

Call `permit.check()` with three arguments. The check returns `true` for an allowed action and `false` for a denied action. If the check fails, for example because the PDP can't be reached, it throws a `PermitException`.

| Argument | Description |
| --- | --- |
| `user` | A `User`. Create one from the user key with `User.of("<user key>")`. The user key is typically the user ID from your authentication provider. |
| `action` | The action key, for example `"create"`. |
| `resource` | A `Resource`. Create one with `Resource.of("<resource key>")`, and set the tenant key with `inTenant()`. |

This example checks whether the user you synced can `create` a `document` in the `default` tenant.

```java
import io.permit.client.Resource;
import io.permit.client.User;

boolean permitted = permit.check(
    User.of(user.key()),
    "create",
    Resource.of("document").inTenant("default"));

if (permitted) {
  System.out.println("User is PERMITTED to create a document");
} else {
  System.out.println("User is NOT PERMITTED to create a document");
}
```

After the PDP receives the role assignment, the example prints `User is PERMITTED to create a document`. If you see `User is NOT PERMITTED to create a document`, verify the role and tenant keys and retry after the PDP syncs.

> **Warning: Deny access when a check throws**
>
> `PermitException` is an unchecked exception, so the compiler doesn't remind you to handle it. Allow the action only when the check returns `true`. If you catch the exception, deny the action. See [Handle errors and retries in the Java SDK](/sdk/java/errors-and-retries/#deny-on-failure).

In a multi-tenant application, pass the tenant key to `inTenant()` on the resource. To look up the keys of your tenants, call [`permit.tenants().all()`](/sdk/java/tenant/list/).

> **Note: Where checks run and where user data is stored**
>
> `permit.check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you sync with `permit.users().sync()` are stored in the Permit control plane.

### Check ABAC permissions with the Java SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass a `User` and a `Resource` that carry attributes, set with `withAttribute()` or `withAttributes()`. This example assumes that your policy uses the boolean user attribute `isAllowed` and the boolean resource attribute `hasApproval`. Replace `[ABAC_USER_ID]` with the key of a test user whose roles do not already grant `document:create`.

```java
User userWithAttributes = User.of("[ABAC_USER_ID]")
    .withAttribute("isAllowed", true);

Resource resourceWithAttributes = Resource.of("document")
    .inTenant("default")
    .withAttribute("hasApproval", true);

boolean allowed = permit.check(userWithAttributes, "create", resourceWithAttributes);
```

For more check options, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

### Run a full Java example app (Spring Boot)

This single-file Spring Boot app syncs a user, assigns the user the `admin` role in the `default` tenant, and runs a permission check on each request to its root URL.

1. Create a Spring Boot web project that uses Java 17 or later and includes the Permit.io Java SDK dependency.
2. Save the following code as `DemoApplication.java` in the `com.example.myproject` package.
3. Set `PERMIT_API_KEY` and replace `[A_USER_ID]` with a test user key. The app checks that fixed identity for every request. In production, get the user key from the authenticated session.

```java
package com.example.myproject;

import io.permit.client.Permit;
import io.permit.client.Resource;
import io.permit.client.User;
import io.permit.client.model.UserCreate;
import io.permit.client.model.UserRead;
import io.permit.client.model.UserRoleCreate;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.context.annotation.Bean;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@SpringBootApplication
public class DemoApplication {

	private final Permit permit;
	private final UserRead user;

	// Spring closes the client when the app stops
	@Bean
	static Permit permit() {
		return Permit.builder()
			.pdpUrl("http://localhost:7766")
			.build();
	}

	public DemoApplication(Permit permit) {
		this.permit = permit;

		// typically you would sync a user to the permission system
		// and assign an initial role when the user signs up to the system
		this.user = permit.users().sync(
			// the user "key" is any id that identifies the user uniquely
			// but is typically taken straight from the user JWT `sub` claim
			UserCreate.builder("[A_USER_ID]")
				.email("user@example.com")
				.firstName("Joe")
				.lastName("Doe")
				.build()
		).user();

		// assign the `admin` role to the user in the `default` tenant
		permit.users().assignRole(
			user.key(),
			UserRoleCreate.builder("admin").tenant("default").build()
		);
	}

	@GetMapping("/")
	ResponseEntity<String> home() {
		User subject = User.of(user.key());
		String action = "create";
		Resource resource = Resource.of("document").inTenant("default");

		// to run a permission check, use permit.check()
		// a check that fails throws, and the app returns 500 without creating a document
		boolean permitted = permit.check(subject, action, resource);

		if (permitted) {
			return ResponseEntity.status(HttpStatus.OK).body(
				"Joe Doe is PERMITTED to create document!"
			);
		} else {
			return ResponseEntity.status(HttpStatus.FORBIDDEN).body(
				"Joe Doe is NOT PERMITTED to create document!"
			);
		}
	}

	public static void main(String[] args) {
		SpringApplication.run(DemoApplication.class, args);
	}
}
```

4. Start the app, for example with `./mvnw spring-boot:run` or `./gradlew bootRun`.
5. Open the app's root URL (`http://localhost:8080` by default in Spring Boot) in a browser.

If the `admin` role grants `create` on `document`, the page returns HTTP `200` with `Joe Doe is PERMITTED to create document!`. Otherwise, the page returns HTTP `403` with `Joe Doe is NOT PERMITTED to create document!`.

### Explore the Java example repository

The [Java quickstart example](https://github.com/permitio/examples/tree/main/java-quickstart) in the permitio/examples repository contains a Spring Boot blog API that uses the Permit.io Java SDK. The example covers:

- RBAC (role-based access control) policy
- ABAC policy
- ReBAC (relationship-based access control) policy
- Terraform setup
- Runs with Docker Compose and a local PDP

> **Warning: Use a fresh Permit environment**
>
> Docker Compose applies the sample Terraform policy. Each time the app starts, it deletes all `blog` and `comment` resource instances in the configured environment.

Clone the repository and copy the sample environment file.

```bash
git clone https://github.com/permitio/examples
cd examples/java-quickstart
cp .env.example .env
```

Set `PERMIT_API_KEY` in `.env` to your environment API key, then start the PDP, the policy setup, and the app:

```bash
docker compose up --build
```

Swagger UI is then at `http://localhost:8080/swagger-ui/index.html`. The folder's README has the walkthrough.

(Image: Swagger UI of the Blog API in the Java example, listing the blog, comment and user routes)

In Swagger UI, **Authorize** takes the user key that the app passes to `permit.check()`:

(Image: Swagger UI Available authorizations dialog with the user key other-user entered)

When `permit.check()` denies an action, the app returns 403:

(Image: A 403 Forbidden response in Swagger UI: Permit denied my-user the action update on comment:1)

**Python (sync)**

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

**Python (asyncio)**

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

**Ruby**

### Install and initialize the Ruby SDK

Add the `permit-sdk` gem, create a `Permit::Client` that connects to your PDP, and sync a user. The SDK needs Ruby 3.3 or later.

1. Add the gem to your `Gemfile`:

   ```ruby
   source 'https://rubygems.org'

   gem 'permit-sdk', '~> 1.0'
   ```

   Install it with Bundler:

   ```bash
   bundle install
   ```

   Bundler compiles the `json` gem that the SDK uses, so the machine needs a C compiler. In a small Docker image, install one first: the package `build-essential` in `ruby:4.0-slim`, or `build-base` in Alpine Linux.

   If your application uses version 0.0.4 of the gem or a Git revision of the SDK, see [Upgrade the Ruby SDK to version 1](/sdk/ruby/upgrade-to-v1/).
2. Set the `PERMIT_API_KEY` environment variable to your environment API key, and create a client:

   ```ruby
   require 'permit-sdk'

   # reads the API key from the PERMIT_API_KEY environment variable
   permit = Permit::Client.new(pdp_url: 'http://localhost:7766')
   ```

   Create one client for your application. All threads can use it at the same time.

   | Setting | Description |
   | --- | --- |
   | `api_key:` | Your environment API key. Without this setting, the client reads `PERMIT_API_KEY`. If both are missing, `Permit::Client.new` raises an `ArgumentError`. |
   | `pdp_url:` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. Without this setting, the client reads `PERMIT_PDP_URL`, and then uses `http://localhost:7766`. |

   For timeouts, retries, and the other settings, see [Configure the Ruby SDK](/sdk/ruby/configuration/).
3. Sync a test user and assign a role. Use a test environment with a `document` resource that has a `create` action, and an `admin` role that grants `document:create`. Replace `john@permit.io` with the test user's key.

   ```ruby
   # creates the user, or updates the user with this key
   result = permit.users.sync(
     key: 'john@permit.io',
     email: 'john@permit.io', # optional
     first_name: 'John', # optional
     last_name: 'Smith', # optional
     # optional: ABAC policies can use the attributes in each check
     attributes: { age: 20, subscription: 'pro' }
   )
   puts result.created? ? 'Created the user' : 'Updated the user'

   # assigns the `admin` role to the user in the `default` tenant
   permit.users.assign_role(result.user.key, role: 'admin', tenant: 'default')
   ```

   In your application, call [`permit.users.sync`](/sdk/ruby/user/sync/) after you authenticate the user. Assign roles only from trusted application logic.

### Check permissions with the Ruby SDK

Call `permit.check(user, action, resource)`. The check returns `true` for an allowed action and `false` for a denied action. If the check fails, for example because the PDP can't be reached, it raises a `Permit::Error`.

| Argument | Description |
| --- | --- |
| `user` | The user key as a string, or a hash with `key` and optional `email`, `first_name`, `last_name`, and `attributes`. The user key is typically the user ID from your authentication provider. |
| `action` | The action key as a string, for example `'create'`. |
| `resource` | A resource type such as `'document'`, a resource instance such as `'document:report-7'`, or a hash with `type` and optional `key`, `tenant`, and `attributes`. |
| `context:` | An optional hash with data about the request, such as an IP address. |

This example checks whether the user you synced can `create` a `document` in the `default` tenant:

```ruby
permitted = permit.check('john@permit.io', 'create', { type: 'document', tenant: 'default' })

if permitted
  puts 'John is PERMITTED to create a document'
else
  puts 'John is NOT PERMITTED to create a document'
end
```

After the PDP receives the role assignment, the example prints `John is PERMITTED to create a document`. If you see `John is NOT PERMITTED to create a document`, verify the role and tenant keys, and retry after the PDP syncs.

Write the braces around a hash. Without them, Ruby takes `type:` and `tenant:` for keywords of `check`, and raises an `ArgumentError`.

> **Warning: Deny access when a check raises**
>
> Allow the action only when the check returns `true`. If you rescue `Permit::Error`, deny the action. See [Handle errors and retries in the Ruby SDK](/sdk/ruby/errors-and-retries/#deny-on-failure).

In a multi-tenant application, pass the tenant key in the `tenant` field of the resource. Take the key from the object that you stored, not from the request or a fixed value. To read the keys of your tenants, call `permit.tenants.all`.

> **Note: Where checks run and where user data is stored**
>
> `permit.check` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you sync with `permit.users.sync` are stored in the Permit control plane.

### Check ABAC permissions with the Ruby SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass a user and a resource with `attributes`. This example assumes that your policy uses the user attribute `department` and the resource attribute `approved`:

```ruby
user = { key: 'john@permit.io', attributes: { department: 'finance' } }
document = { type: 'document', tenant: 'default', attributes: { approved: true } }

permitted = permit.check(user, 'create', document)
```

The attributes count for this check only, and don't change what Permit has stored.

### Run a full Ruby example app

This WEBrick app listens on port `4000` and runs a permission check on each request.

1. Add WEBrick to the bundle that contains `permit-sdk`:

   ```bash
   bundle add webrick
   ```
2. Save the following code as `app.rb`. Set `PERMIT_API_KEY` in your environment, and replace `john@permit.io` with the key of a user in that environment. In production, take the user key from the authenticated session.

   ```ruby
   require 'json'
   require 'permit-sdk'
   require 'webrick'

   permit = Permit::Client.new(pdp_url: 'http://localhost:7766')
   server = WEBrick::HTTPServer.new(BindAddress: '127.0.0.1', Port: 4000)

   server.mount_proc '/' do |_, res|
     document = { type: 'document', tenant: 'default' }
     permitted = permit.check('john@permit.io', 'create', document)

     # a check that fails raises, and the app returns 500
     res.status = permitted ? 200 : 403
     res['Content-Type'] = 'application/json'
     res.body = JSON.generate(user: 'john@permit.io', permitted: permitted)
   end

   trap('INT') { server.shutdown }
   server.start
   ```
3. Run the app:

   ```bash
   bundle exec ruby app.rb
   ```
4. Open `http://127.0.0.1:4000` in a browser.

If the user's role grants `create` on `document`, the page returns HTTP `200` with this body:

```json
{"user":"john@permit.io","permitted":true}
```

Otherwise, the page returns HTTP `403` with `"permitted":false`. If you expect an allow, check that the user has a role that grants `create` on `document`, in the environment of your API key.

If the check fails, `permit.check` raises an error, and the page returns HTTP `500`. For example, the container PDP can't be reached, or it runs with another API key than the app.

For more check options, see [Permission checks with the Ruby SDK](/sdk/ruby/permission-checks/).

**PHP**

### Install and initialize the PHP SDK

Install the `permitio/permit-php` package, create a `Permit` client that connects to your PDP, and sync a user. The SDK needs PHP 8.3 or later in a 64-bit build, with the extensions `curl` and `json`.

1. Install the package with [Composer](https://getcomposer.org/):

   ```bash
   composer require permitio/permit-php
   ```

   If your application uses the `dev-main` branch of the SDK, see [Upgrade the PHP SDK to version 1](/sdk/php/upgrade-to-v1/).
2. Set the `PERMIT_API_KEY` environment variable to your environment API key, and create a client. Save this file as `check.php`, next to the `vendor` folder:

   ```php
   <?php

   declare(strict_types=1);

   use Permit\Permit;

   require __DIR__ . '/vendor/autoload.php';

   // reads the API key from the PERMIT_API_KEY environment variable
   $permit = new Permit(pdpUrl: 'http://localhost:7766');
   ```

   Create one client for your application. In Laravel or Symfony, register the client as a service. See [Use the PHP SDK in Laravel and Symfony](/sdk/php/web-frameworks/).

   | Argument | Description |
   | --- | --- |
   | `apiKey` | Your environment API key. Without this argument, the client reads `PERMIT_API_KEY`. If both are missing, `new Permit()` throws an `\InvalidArgumentException`. |
   | `pdpUrl` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. Without this argument, the client reads `PERMIT_PDP_URL`, and then uses `http://localhost:7766`. |

   For timeouts, retries, and the other settings, see [Configure the PHP SDK](/sdk/php/configuration/).
3. Sync a test user and assign a role. Use a test environment with a `document` resource that has a `create` action, and an `admin` role that grants `document:create`. Replace `john@permit.io` with the test user's key.

   ```php
   use Permit\Model\UserCreate;
   use Permit\Model\UserRoleCreate;

   // creates the user, or updates the user with this key
   $result = $permit->users()->sync(new UserCreate(
       'john@permit.io',
       email: 'john@permit.io', // optional
       firstName: 'John', // optional
       lastName: 'Smith', // optional
       // optional: ABAC policies can use the attributes in each check
       attributes: ['age' => 20, 'subscription' => 'pro'],
   ));
   echo $result->created ? 'Created the user' : 'Updated the user', "\n";

   // assigns the `admin` role to the user in the `default` tenant
   $permit->users()->assignRole('john@permit.io', new UserRoleCreate('admin', tenant: 'default'));
   ```

   In your application, call `$permit->users()->sync()` after you authenticate the user. Assign roles only from trusted application logic.

### Check permissions with the PHP SDK

Call `$permit->check($user, $action, $resource)`. The check returns `true` for an allowed action and `false` for a denied action. If the check fails, for example because the PDP can't be reached, it throws a `PermitException`.

| Argument | Description |
| --- | --- |
| `user` | The user key as a string, or a `CheckUser` with the key and optional `attributes`. The user key is typically the user ID from your authentication provider. |
| `action` | The action key as a string, for example `'create'`. |
| `resource` | A resource type such as `'document'`, a resource instance such as `'document:report-7'`, or a `CheckResource` with the type and optional `key`, `tenant`, and `attributes`. |
| `context` | An optional array with data about the request, such as an IP address. |

This example checks whether the user you synced can `create` a `document` in the `default` tenant:

```php
use Permit\CheckResource;

$document = new CheckResource('document', tenant: 'default');
$permitted = $permit->check('john@permit.io', 'create', $document);

if ($permitted) {
    echo "John is PERMITTED to create a document\n";
} else {
    echo "John is NOT PERMITTED to create a document\n";
}
```

After the PDP receives the role assignment, the example prints `John is PERMITTED to create a document`. If you see `John is NOT PERMITTED to create a document`, verify the role and tenant keys, and retry after the PDP syncs.

> **Warning: Deny access when a check throws**
>
> Allow the action only when the check returns `true`. If you catch a `PermitException`, deny the action. See [Handle errors and retries in the PHP SDK](/sdk/php/errors-and-retries/#deny-on-failure).

In a multi-tenant application, pass the tenant key as `tenant` of the `CheckResource`. Take the key from the object that you stored, not from the request or a fixed value. To read the keys of your tenants, call `$permit->tenants()->all()`.

> **Note: Where checks run and where user data is stored**
>
> `$permit->check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you sync with `$permit->users()->sync()` are stored in the Permit control plane.

### Check ABAC permissions with the PHP SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass a `CheckUser` and a `CheckResource` with `attributes`. This example assumes that your policy uses the user attribute `department` and the resource attribute `approved`:

```php
use Permit\CheckResource;
use Permit\CheckUser;

$user = new CheckUser('john@permit.io', attributes: ['department' => 'finance']);
$document = new CheckResource('document', tenant: 'default', attributes: ['approved' => true]);

$permitted = $permit->check($user, 'create', $document);
```

If you add this example to `check.php`, leave out its line `use Permit\CheckResource;`. The file already has this line, and PHP doesn't accept it twice.

The attributes count for this check only, and don't change what Permit has stored.

### Run a full PHP example app

This script answers each web request with the result of a permission check, on the built-in web server of PHP.

1. Save the following code as `app.php`, next to the `vendor` folder. Set `PERMIT_API_KEY` in your environment, and replace `john@permit.io` with the key of a user in that environment. In production, take the user key from the authenticated session.

   ```php
   <?php

   declare(strict_types=1);

   use Permit\CheckResource;
   use Permit\Exception\PermitException;
   use Permit\Permit;

   require __DIR__ . '/vendor/autoload.php';

   $permit = new Permit(pdpUrl: 'http://localhost:7766');
   $document = new CheckResource('document', tenant: 'default');

   try {
       $permitted = $permit->check('john@permit.io', 'create', $document);
       http_response_code($permitted ? 200 : 403);
       $answer = ['user' => 'john@permit.io', 'permitted' => $permitted];
   } catch (PermitException $e) {
       error_log($e->getMessage());
       http_response_code(503);
       $answer = ['error' => 'The permission check failed'];
   }

   header('Content-Type: application/json');
   echo json_encode($answer, JSON_THROW_ON_ERROR);
   ```
2. Run the app:

   ```bash
   php -S 127.0.0.1:4000 app.php
   ```
3. Open `http://127.0.0.1:4000` in a browser.

If the user's role grants `create` on `document`, the page returns HTTP `200` with this body:

```json
{"user":"john@permit.io","permitted":true}
```

Otherwise, the page returns HTTP `403` with `"permitted":false`. If you expect an allow, check that the user has a role that grants `create` on `document`, in the environment of your API key.

If the check fails, the page returns HTTP `503`, and the app logs the reason. For example, the container PDP can't be reached, or it runs with another API key than the app.

For more check options, see [Permission checks with the PHP SDK](/sdk/php/permission-checks/).

**Erlang**

### Install and initialize the Erlang SDK

Install the `permitio` package, start a client that connects to your PDP, and sync a user. The SDK needs Erlang/OTP 27.3.4 or later. From Elixir, see [Use the SDK from Elixir](/sdk/erlang/configuration/#elixir).

1. Add the package from [Hex](https://hex.pm/packages/permitio) to the `rebar.config` file of your application. To start from an empty application, run `rebar3 new app my_app` first.

   ```erlang
   {deps, [{permitio, "~> 1.0"}]}.
   ```

   If your application uses the `openapi` application from the `permit-erlang` repository, see [Upgrade the Erlang SDK to version 1](/sdk/erlang/upgrade-to-v1/).
2. Add `permitio` to `applications` in the `.app.src` file of your application, so that the SDK starts before your application:

   ```erlang
   {applications, [kernel, stdlib, permitio]}
   ```
3. Set the `PERMIT_API_KEY` environment variable to your environment API key, and run `rebar3 shell` in the folder of your application. Start a client in the shell:

   ```erlang
   %% reads the API key from the PERMIT_API_KEY environment variable
   {ok, Permit} = permitio:start_link(#{pdp_url => ~"http://localhost:7766"}).
   ```

   The client is linked to the process that starts it. In a shell, an error in a later line ends that process and the client, so start the client again after an error. In your application, start one client in a supervisor. See [Use the client in your application](/sdk/erlang/configuration/#create-a-client).

   | Option | Description |
   | --- | --- |
   | `api_key` | Your environment API key. Without this option, the client reads `PERMIT_API_KEY`. If both are missing, `permitio:start_link/1` returns an error of the kind `invalid_config`. |
   | `pdp_url` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. Without this option, the client reads `PERMIT_PDP_URL`, and then uses `http://localhost:7766`. |

   For timeouts, retries, and the other settings, see [Configure the Erlang SDK](/sdk/erlang/configuration/).
4. Sync a test user and assign a role. Use a test environment with a `document` resource that has a `create` action, and an `admin` role that grants `document:create`. Replace `john@permit.io` with the test user's key.

   ```erlang
   %% creates the user, or updates the user with this key
   {ok, #{created := IsNew}} = permitio_users:sync(Permit, #{
       key => ~"john@permit.io",
       email => ~"john@permit.io", % optional
       first_name => ~"John", % optional
       last_name => ~"Smith", % optional
       %% optional: ABAC policies can use the attributes in each check
       attributes => #{age => 20, subscription => ~"pro"}
   }).

   %% assigns the `admin` role to the user in the `default` tenant
   {ok, _} = permitio_users:assign_role(
       Permit, ~"john@permit.io", #{role => ~"admin", tenant => ~"default"}
   ).
   ```

   In your application, call `permitio_users:sync/2` after you authenticate the user. Assign roles only from trusted application logic.

The SDK takes texts as binaries. `~"john"` is the short form of `<<"john"/utf8>>`. A string such as `"john"` is an error.

### Check permissions with the Erlang SDK

Call `permitio:check(Client, User, Action, Resource)`. The check returns `{ok, true}` for an allowed action and `{ok, false}` for a denied action. If the check fails, for example because the PDP can't be reached, it returns `{error, Error}`.

| Argument | Description |
| --- | --- |
| `Client` | The client that `permitio:start_link/1` returned, or its name. |
| `User` | The user key, or a map with the key as `key` and optional `attributes`. The user key is typically the user ID from your authentication provider. |
| `Action` | The action key, for example `~"create"`. |
| `Resource` | A resource type such as `~"document"`, a resource instance such as `~"document:report-7"`, or a map with the `type` and optional `key`, `tenant`, and `attributes`. |

A fifth argument takes options, such as `#{context => #{ip => ~"192.0.2.7"}}` with data about the request.

This example checks whether the user you synced can `create` a `document` in the `default` tenant:

```erlang
Document = #{type => ~"document", tenant => ~"default"},
case permitio:check(Permit, ~"john@permit.io", ~"create", Document) of
    {ok, true} -> io:format("John is PERMITTED to create a document~n");
    {ok, false} -> io:format("John is NOT PERMITTED to create a document~n");
    {error, #{message := Message}} -> io:format("The check failed: ~ts~n", [Message])
end.
```

After the PDP receives the role assignment, the example prints `John is PERMITTED to create a document`. If you see `John is NOT PERMITTED to create a document`, verify the role and tenant keys, and retry after the PDP syncs.

> **Warning: Allow the action only for `{ok, true}`**
>
> A match such as `{ok, _} = permitio:check(...)` also succeeds when the PDP denies the action. Match `{ok, true}`, and deny the action for every other result. See [Handle errors and retries in the Erlang SDK](/sdk/erlang/errors-and-retries/#deny-on-failure).

In a multi-tenant application, pass the tenant key as `tenant` of the resource. Take the key from the object that you stored, not from the request or a fixed value. To read the keys of your tenants, call `permitio_pages:to_list(permitio_tenants:all(Permit))`.

> **Note: Where checks run and where user data is stored**
>
> `permitio:check/4` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you sync with `permitio_users:sync/2` are stored in the Permit control plane.

### Check ABAC permissions with the Erlang SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass maps with `attributes`. This example assumes that your policy uses the user attribute `department` and the resource attribute `approved`:

```erlang
User = #{key => ~"john@permit.io", attributes => #{department => ~"finance"}},
ApprovedDocument = #{
    type => ~"document", tenant => ~"default", attributes => #{approved => true}
},

{ok, IsPermitted} = permitio:check(Permit, User, ~"create", ApprovedDocument).
```

The attributes count for this check only, and don't change what Permit has stored.

### Run a full Erlang example app

This module answers each web request with the result of a permission check, on the web server of Erlang/OTP.

1. Save the following code as `src/permit_web.erl` in your application. Set `PERMIT_API_KEY` in your environment, and replace `john@permit.io` with the key of a user in that environment. In production, take the user key from the authenticated session.

   ```erlang
   -module(permit_web).
   -include_lib("inets/include/httpd.hrl").
   -include_lib("kernel/include/logger.hrl").

   -export([start/0, do/1]).

   start() ->
       {ok, _} = application:ensure_all_started([inets, permitio]),
       {ok, _} = permitio:start_link(#{name => my_permit, pdp_url => ~"http://localhost:7766"}),
       {ok, _} = inets:start(httpd, [
           {bind_address, {127, 0, 0, 1}},
           {port, 4000},
           {server_name, "localhost"},
           {server_root, "."},
           {document_root, "."},
           {modules, [?MODULE]}
       ]),
       ok.

   %% the web server calls this function for each request
   do(#mod{}) ->
       Document = #{type => ~"document", tenant => ~"default"},
       case permitio:check(my_permit, ~"john@permit.io", ~"create", Document) of
           {ok, true} ->
               answer(200, #{user => ~"john@permit.io", permitted => true});
           {ok, false} ->
               answer(403, #{user => ~"john@permit.io", permitted => false});
           {error, #{message := Message}} ->
               ?LOG_ERROR("~ts", [Message]),
               answer(503, #{error => ~"The permission check failed"})
       end.

   answer(Status, Json) ->
       Body = iolist_to_binary(json:encode(Json)),
       Head = [
           {code, Status},
           {content_type, "application/json"},
           {content_length, integer_to_list(byte_size(Body))}
       ],
       {break, [{response, {response, Head, [Body]}}]}.
   ```
2. Add `inets` to `applications` in the `.app.src` file of your application, and start the web server in the shell:

   ```bash
   rebar3 shell --eval "permit_web:start()."
   ```
3. Open `http://127.0.0.1:4000` in a browser.

If the user's role grants `create` on `document`, the page returns HTTP `200` with this body:

```json
{"user":"john@permit.io","permitted":true}
```

Otherwise, the page returns HTTP `403` with `"permitted":false`. If you expect an allow, check that the user has a role that grants `create` on `document`, in the environment of your API key.

If the check fails, the page returns HTTP `503`, and the module logs the reason. For example, the container PDP can't be reached, or it runs with another API key than the application.

For more check options, see [Permission checks with the Erlang SDK](/sdk/erlang/permission-checks/).

**C++**

### Install and initialize the C++ SDK

Add the SDK to a CMake project, create a `permit::Client` that connects to your PDP, and sync a user. The SDK needs C++17, CMake 3.22 or later, and libcurl 7.87.0 or later. macOS has a libcurl that works. On Debian 12 and later and on Ubuntu 24.04 and later, install the package `libcurl4-openssl-dev`. For other systems, see [Install the SDK with vcpkg](/sdk/cpp/configuration/#vcpkg).

1. Save this file as `CMakeLists.txt` in an empty folder. `URL_HASH` is the checksum of `permit-cpp-1.0.0.tar.gz`, which the file `SHA256SUMS` of the [release](https://github.com/permitio/permit-cpp/releases/tag/v1.0.0) lists.

   ```cmake
   cmake_minimum_required(VERSION 3.22...4.0)
   project(permit-quickstart LANGUAGES CXX)

   include(FetchContent)
   FetchContent_Declare(
     Permit
     URL https://github.com/permitio/permit-cpp/releases/download/v1.0.0/permit-cpp-1.0.0.tar.gz
     URL_HASH SHA256=05c84abba1cbea1b75d6620eb6b681904a3ce3700c8e6051019f57c72b2e76e1
   )
   FetchContent_MakeAvailable(Permit)

   add_executable(permit-quickstart main.cpp)
   target_link_libraries(permit-quickstart PRIVATE Permit::Permit)
   ```

   If your application uses the Qt client from the `permit-cpp` repository, see [Upgrade the C++ SDK to version 1](/sdk/cpp/upgrade-to-v1/).
2. Set the `PERMIT_API_KEY` environment variable to your environment API key. In `main.cpp`, create a client:

   ```cpp
   #include <iostream>

   #include <permit/permit.h>

   int main() {
     permit::ClientOptions options;  // reads the API key from PERMIT_API_KEY
     options.pdp_url = "http://localhost:7766";
     const permit::Client client(options);

     std::cout << client << '\n';  // prints the URLs, and no key
   }
   ```

   Create one client for your application, and share it between threads.

   | Option | Description |
   | --- | --- |
   | `api_key` | Your environment API key. Without this option, the client reads `PERMIT_API_KEY`. If both are missing, the constructor throws a `std::invalid_argument`. |
   | `pdp_url` | The URL of the PDP that evaluates checks: `http://localhost:7766` for the container PDP, or `https://cloudpdp.api.permit.io` for the Cloud PDP. Without this option, the client reads `PERMIT_PDP_URL`, and then uses `http://localhost:7766`. |

   For timeouts, retries, and the other settings, see [Configure the C++ SDK](/sdk/cpp/configuration/).
3. Sync a test user and assign a role. Use a test environment with a `document` resource that has a `create` action, and an `admin` role that grants `document:create`. Replace `john@permit.io` with the test user's key.

   ```cpp
   permit::UserCreate user("john@permit.io");
   user.email = "john@permit.io";  // optional
   user.first_name = "John";       // optional
   user.last_name = "Smith";       // optional
   // optional: ABAC policies can use the attributes in each check
   user.attributes = {{"age", 20}, {"subscription", "pro"}};

   // creates the user, or updates the user with this key
   const permit::UserSyncResult result = client.users().sync(user);
   std::cout << (result.created ? "Created the user\n" : "Updated the user\n");

   // assigns the `admin` role to the user in the `default` tenant
   permit::UserRoleCreate admin("admin");
   admin.tenant = "default";
   client.users().assign_role("john@permit.io", admin);
   ```

   In your application, call `client.users().sync()` after you authenticate the user. Assign roles only from trusted application logic.
4. Build and run the program:

   ```bash
   cmake -S . -B build
   cmake --build build
   ./build/permit-quickstart
   ```

### Check permissions with the C++ SDK

Call `client.check(user, action, resource)`. The check returns `true` for an allowed action and `false` for a denied action. If the check fails, for example because the PDP can't be reached, it throws a `permit::Error`.

| Argument | Description |
| --- | --- |
| `user` | The user key, or a `permit::User` with the key and optional `attributes`. The user key is typically the user ID from your authentication provider. |
| `action` | The action key, for example `"create"`. |
| `resource` | A resource type such as `"document"`, a resource instance such as `"document:report-7"`, or a `permit::Resource` with the type and optional `key`, `tenant`, and `attributes`. |
| `context` | An optional `permit::JsonObject` with data about the request, such as an IP address. |

This example checks whether the user you synced can `create` a `document` in the `default` tenant:

```cpp
permit::Resource document("document");
document.tenant = "default";

if (client.check("john@permit.io", "create", document)) {
  std::cout << "John is PERMITTED to create a document\n";
} else {
  std::cout << "John is NOT PERMITTED to create a document\n";
}
```

After the PDP receives the role assignment, the example prints `John is PERMITTED to create a document`. If you see `John is NOT PERMITTED to create a document`, verify the role and tenant keys, and retry after the PDP syncs.

> **Warning: Deny access when a check throws**
>
> Allow the action only when the check returns `true`. If you catch a `permit::Error`, deny the action. See [Handle errors and retries in the C++ SDK](/sdk/cpp/errors-and-retries/#deny-on-failure).

In a multi-tenant application, pass the tenant key as `tenant` of the resource. Take the key from the object that you stored, not from the request or a fixed value. To read the keys of your tenants, loop over `client.tenants().all()`.

> **Note: Where checks run and where user data is stored**
>
> `client.check()` sends each check to the PDP URL you configure. A container PDP evaluates checks on your machine, using policy and data that the PDP loads from Permit. Users, roles, and attributes that you sync with `client.users().sync()` are stored in the Permit control plane.

### Check ABAC permissions with the C++ SDK

An attribute-based access control (ABAC) policy grants permissions based on user and resource attributes, grouped into user sets and resource sets. See [ABAC policy components](/how-to/build-policies/abac/components/). ABAC checks need a container PDP.

To check an ABAC policy, pass a `permit::User` and a `permit::Resource` with `attributes`. This example assumes that your policy uses the user attribute `department` and the resource attribute `approved`:

```cpp
permit::User finance_user("john@permit.io");
finance_user.attributes = {{"department", "finance"}};

permit::Resource approved_document("document");
approved_document.tenant = "default";
approved_document.attributes = {{"approved", true}};

const bool permitted = client.check(finance_user, "create", approved_document);
```

The attributes count for this check only, and don't change what Permit has stored.

### Run a full C++ example app

This program checks whether a user can create a document, and reports the result as text and as its exit code.

1. Replace the contents of `main.cpp`. Set `PERMIT_API_KEY` in your environment. In production, take the user key from the authenticated session.

   ```cpp
   #include <exception>
   #include <iostream>

   #include <permit/permit.h>

   int main(int argc, char* argv[]) {
     if (argc != 2) {
       std::cerr << "Usage: permit-quickstart <user key>\n";
       return 2;
     }
     try {
       permit::ClientOptions options;
       options.pdp_url = "http://localhost:7766";
       const permit::Client client(options);

       permit::Resource document("document");
       document.tenant = "default";

       if (!client.check(argv[1], "create", document)) {
         std::cout << argv[1] << " is NOT PERMITTED to create a document\n";
         return 1;
       }
       std::cout << argv[1] << " is PERMITTED to create a document\n";
     } catch (const std::exception& error) {
       std::cerr << "The permission check failed: " << error.what() << '\n';
       return 2;
     }
   }
   ```
2. Build the program and run it with the key of a user in your environment:

   ```bash
   cmake --build build
   ./build/permit-quickstart john@permit.io
   ```

If the user's role grants `create` on `document`, the program prints this line and exits with code 0:

```text
john@permit.io is PERMITTED to create a document
```

Otherwise, the program prints `NOT PERMITTED` and exits with code 1. If you expect an allow, check that the user has a role that grants `create` on `document`, in the environment of your API key.

If the check fails, the program prints `The permission check failed` with the reason, and exits with code 2. For example, the container PDP can't be reached, or it runs with another API key than the program.

For more check options, see [Permission checks with the C++ SDK](/sdk/cpp/permission-checks/).

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each `permit.check()` call from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so `permit.check()` can evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Run the PDP](/overview/run-pdp/) and choose between the Cloud PDP and a container PDP.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Compare SDK features by language](/sdk/sdks-overview/).
