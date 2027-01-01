path: /sdk/golang/quickstart-golang/
title: Check permissions with the Go SDK

# Check permissions with the Go SDK

Connect a Go application to Permit.io and call the client's `Check()` method to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from Go code. It describes version 2 of the SDK, which needs Go 1.26.0 or later. To move an application from version 1, see [Upgrade the Go SDK from v1 to v2](/sdk/golang/upgrade-from-v1/).

For the reference of every type and method, see the [permit package on pkg.go.dev](https://pkg.go.dev/github.com/permitio/permit-golang/v2).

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

## 3. Install the Go SDK and check permissions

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

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## Go SDK pages by task

| Task | Page |
| --- | --- |
| Set URLs, timeouts, the API key scope, certificates, and logging | [Configure the Go SDK](/sdk/golang/configuration/) |
| Check a permission, many permissions at once, or filter a slice | [Permission checks](/sdk/golang/permission-checks/) |
| Protect the routes of a net/http, chi, Gin, Echo, or gRPC server | [Web frameworks](/sdk/golang/web-frameworks/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the Go SDK](/sdk/golang/errors-and-retries/) |
| Create users and give them roles | [Users, tenants, and roles](/sdk/golang/users-and-roles/), [Sync a user](/sdk/golang/user/SyncUser/), [Assign a role](/sdk/golang/user/AssignRole/) |
| Give a set of users the same access | [Manage user groups](/sdk/golang/groups/) |
| Create tenants | [Create a tenant](/sdk/golang/tenant/Create/) |
| Define roles and resources from code | [Create a role](/sdk/golang/role/Create/), [Create a resource](/sdk/golang/resource/Create/) |
| Read every page of a list | [Lists and pagination](/sdk/golang/lists-and-pagination/) |
| Write many objects in one request | [Bulk operations](/sdk/golang/bulk-operations/) |
| Use the queries that only a container PDP serves | [Container PDP queries](/sdk/golang/container-pdp-queries/) |
| Ask for decisions in the format of the OpenID AuthZEN API | [AuthZEN API](/sdk/golang/authzen/) |
| Manage projects, environments, and API keys, and read audit logs | [Environment administration](/sdk/golang/environment-administration/) |
| Use access requests, operation approvals, and Policy Guards | [Early access features](/sdk/golang/early-access/) |
| Test your code without a PDP | [Testing](/sdk/golang/testing/) |
| Find the cause of an error or of an unexpected decision | [Troubleshooting](/sdk/golang/troubleshooting/) |
| Look up a call by its name | [Reference of calls](/sdk/golang/reference-of-calls/) |
| Move an application from version 1 | [Upgrade the Go SDK from v1 to v2](/sdk/golang/upgrade-from-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Compare SDK features by language](/sdk/sdks-overview/).
