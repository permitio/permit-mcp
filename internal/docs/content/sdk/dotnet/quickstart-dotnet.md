path: /sdk/dotnet/quickstart-dotnet/
title: Check permissions with the .NET SDK

# Check permissions with the .NET SDK

Connect a .NET application to Permit.io and call the client's `CheckAsync()` method to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from C# code. It describes version 2 of the SDK, which needs .NET 10 or later. To move an application from version 1, see [Upgrade the .NET SDK from v1 to v2](/sdk/dotnet/upgrade-from-v1/).

For the reference of every type and method, see the [.NET SDK reference](https://permitio.github.io/permit-dotnet/).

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

## 3. Install the .NET SDK and check permissions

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

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## .NET SDK pages by task

| Task | Page |
| --- | --- |
| Check one object, many objects, or a list | [Check permissions](/sdk/dotnet/permission-checks/) |
| Check permissions in an ASP.NET Core application | [Enforce permissions in ASP.NET Core](/sdk/dotnet/aspnet-core/) |
| Set URLs, timeouts, the API key scope, certificates, and logging | [Configure the .NET SDK](/sdk/dotnet/configuration/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the .NET SDK](/sdk/dotnet/errors-and-retries/) |
| Test your code without a PDP | [Test code that uses the .NET SDK](/sdk/dotnet/testing/) |
| Find the cause of a denial or an exception | [Troubleshoot the .NET SDK](/sdk/dotnet/troubleshooting/) |
| Create users and give them roles | [Manage users and roles](/sdk/dotnet/users-and-roles/), [Sync a user](/sdk/dotnet/user/SyncUser/), [Assign a role](/sdk/dotnet/role/AssignRole/) |
| Share one object with a user | [Assign a resource role](/sdk/dotnet/role/AssignResourceRole/) |
| Give a set of users the same access | [Manage user groups](/sdk/dotnet/groups/) |
| Create tenants and choose their users | [Create a tenant](/sdk/dotnet/tenant/CreateTenant/), [Add a user to a tenant](/sdk/dotnet/tenant/AddUser/), [List the users of a tenant](/sdk/dotnet/tenant/ListTenantUsers/) |
| Define roles and resources from code | [Create a role](/sdk/dotnet/role/CreateRole/), [Assign permissions to a role](/sdk/dotnet/role/AssignPermissions/), [Manage resources](/sdk/dotnet/resource/) |
| Protect single objects and connect them | [Manage resource instances](/sdk/dotnet/resource-instance/), [Manage relationship tuples](/sdk/dotnet/relationship-tuple/) |
| Read every page of a list | [Lists and pagination](/sdk/dotnet/lists-and-pagination/) |
| Write many objects in one request | [Bulk operations](/sdk/dotnet/bulk-operations/) |
| Use the queries that only a container PDP serves | [Container PDP queries](/sdk/dotnet/container-pdp-queries/) |
| Ask for decisions in the format of the OpenID AuthZEN API | [AuthZEN API](/sdk/dotnet/authzen/) |
| Manage projects, environments, and API keys, and read audit logs | [Environment administration](/sdk/dotnet/environment-administration/) |
| Use access requests, operation approvals, and Policy Guards | [Early access features](/sdk/dotnet/early-access/) |
| Look up a method | [Reference of calls](/sdk/dotnet/reference-of-calls/) |
| Move an application from version 1 | [Upgrade the .NET SDK from v1 to v2](/sdk/dotnet/upgrade-from-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Compare SDK features by language](/sdk/sdks-overview/).
