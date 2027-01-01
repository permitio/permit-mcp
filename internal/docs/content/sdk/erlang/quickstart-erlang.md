path: /sdk/erlang/quickstart-erlang/
title: Check permissions with the Erlang SDK

# Check permissions with the Erlang SDK

Connect an Erlang application to Permit.io, sync a user, and call `permitio:check/4` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from Erlang or Elixir code. At the end, an Erlang app returns an allow or deny result for each request, and the check appears in the Permit audit log.

You need Erlang/OTP 27.3.4 or later with [rebar3](https://rebar3.org/), or an Elixir version that supports it. The path has these steps:

1. Copy the API key of your environment.
2. Start a policy decision point (PDP), the service that answers the checks.
3. Install the SDK, save a user with a role, and check a permission.
4. Find the check in the audit log.
5. Run all of it as one program, in Erlang or in Elixir.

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

## 3. Install the Erlang SDK and check permissions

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

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## 5. Run the whole program

This module does every step in one run: it saves a user, assigns a role, and asks for two decisions. Your environment needs a `document` resource with the action `create`, and a role `admin` that grants `document:create`.

The option `facts_via_pdp` sends the user and the role through the PDP, and `wait_for_sync` waits until the PDP has them, so the check right after sees the role. Both need a container PDP. If you use the Cloud PDP, set `PERMIT_PDP_URL` to `https://cloudpdp.api.permit.io` and remove both options. The first check can then miss the role, so run the program again after a few seconds.

**Erlang**

1. Save this module in the application from step 3:

   **src/permit_quickstart.erl**

   ```erlang
   -module(permit_quickstart).
   -export([run/0]).

   run() ->
       {ok, _} = application:ensure_all_started(permitio),
       Options = #{facts_via_pdp => true, wait_for_sync => {10_000, fail}},
       {ok, Permit} = permitio:start_link(Options),
       John = ~"john@permit.io",
       maybe
           {ok, #{user := #{key := Key}}} ?=
               permitio_users:sync(Permit, #{key => John, email => John}),
           io:format("saved the user ~ts~n", [Key]),
           {ok, #{role := Role, tenant := Tenant}} ?=
               permitio_users:assign_role(Permit, John, #{role => ~"admin", tenant => ~"default"}),
           io:format("assigned the role ~ts in the tenant ~ts~n", [Role, Tenant]),
           ask(Permit, John),
           ask(Permit, ~"jane@permit.io")
       else
           {error, #{message := Message}} -> io:format("stopped: ~ts~n", [Message])
       end,
       permitio:stop(Permit).

   ask(Permit, User) ->
       Document = #{type => ~"document", tenant => ~"default"},
       case permitio:check(Permit, User, ~"create", Document) of
           {ok, true} -> io:format("~ts may create a document~n", [User]);
           {ok, false} -> io:format("~ts may not create a document~n", [User]);
           {error, #{message := Message}} -> io:format("no decision: ~ts~n", [Message])
       end.
   ```
2. Run it with your API key in the environment:

   ```bash
   rebar3 shell --eval "permit_quickstart:run()."
   ```

**Elixir**

1. Create an application with `mix new my_app`, and add the package to `deps` in `mix.exs`:

   **mix.exs**

   ```elixir
   {:permitio, "~> 1.0"}
   ```
2. Save this module:

   **lib/permit_quickstart.ex**

   ```elixir
   defmodule PermitQuickstart do
     def run do
       options = %{facts_via_pdp: true, wait_for_sync: {10_000, :fail}}
       {:ok, permit} = :permitio.start_link(options)
       john = "john@permit.io"
       admin = %{role: "admin", tenant: "default"}

       with {:ok, %{user: user}} <- :permitio_users.sync(permit, %{key: john, email: john}),
            IO.puts("saved the user #{user.key}"),
            {:ok, assigned} <- :permitio_users.assign_role(permit, john, admin) do
         IO.puts("assigned the role #{assigned.role} in the tenant #{assigned.tenant}")
         ask(permit, john)
         ask(permit, "jane@permit.io")
       else
         {:error, error} ->
           IO.puts("stopped: #{error.message}")
           exit({:shutdown, 1})
       end

       :permitio.stop(permit)
     end

     defp ask(permit, user) do
       case :permitio.check(permit, user, "create", %{type: "document", tenant: "default"}) do
         {:ok, true} -> IO.puts("#{user} may create a document")
         {:ok, false} -> IO.puts("#{user} may not create a document")
         {:error, error} ->
           IO.puts("no decision: #{error.message}")
           exit({:shutdown, 1})
       end
     end
   end
   ```
3. Get the package, and run the module with your API key in the environment:

   ```bash
   mix deps.get
   mix run -e "PermitQuickstart.run()"
   ```

The program prints one line for each step. Jane has no role, so the PDP denies the action:

```text
saved the user john@permit.io
assigned the role admin in the tenant default
john@permit.io may create a document
jane@permit.io may not create a document
```

Stop the PDP and run the program again. The first step then fails, and the program ends with this line. It allows nothing without a decision. The Elixir program also ends with the exit code 1, and the shell of the Erlang program stays open:

**Output without a PDP**

```text
stopped: replace_user: no reply from the PDP at http://localhost:7766 (connection refused). Check that the PDP is running, and that the PDP URL is right. Inside a container, localhost is that container and not its host
```

## When the check says no

`{ok, false}` means that the PDP got the check and found no rule that allows it. Open the entry of the check in the audit log first: its [denial code](/how-to/use-audit-logs/types-and-filtering/#decision-logs), such as `user_not_synced` or `no_role_in_tenant`, names the cause. These are the usual ones:

1. **The user key.** The check needs the same key that you saved, for example the ID and not the email.
2. **The tenant.** A role counts only in the tenant where you assigned it. A check without a tenant asks about the tenant `default`.
3. **The role.** In the Policy Editor, the role needs a check mark for the action on the resource.
4. **The spelling.** `Create` and `create` are different actions. The PDP denies a check with an action or a resource type that doesn't exist, and the call returns no error.
5. **The environment.** The role and its permissions have to be in the environment of your API key. Compare it with the environment that is open in the dashboard.
6. **The time.** A change reaches the PDP a moment after the call returns, unless you wait for it as the program above does.

An `{error, Error}` is not a denial: there is no decision. For example, a container PDP that runs with another API key refuses the check with the status 401 or 403. Read `message` in the error, and see [Troubleshoot the Erlang SDK](/sdk/erlang/troubleshooting/), which lists the messages with their fixes.

## Erlang SDK pages by task

| Task | Page |
| --- | --- |
| Set URLs, timeouts, the API key scope, certificates, and logging, or use the SDK from Elixir | [Configure the Erlang SDK](/sdk/erlang/configuration/) |
| Check permissions before a handler runs | [Check permissions in Cowboy and Phoenix](/sdk/erlang/web-frameworks/) |
| Check many objects, list a user's permissions, or find who has access | [Permission checks with the Erlang SDK](/sdk/erlang/permission-checks/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the Erlang SDK](/sdk/erlang/errors-and-retries/) |
| Create users, tenants, roles, and resources from code | [Manage users and roles with the Erlang SDK](/sdk/erlang/users-and-roles/) |
| Save a user when they sign in | [Sync a user with the Erlang SDK](/sdk/erlang/user/sync/) |
| Give a user a role on one object | [Assign a resource role](/sdk/erlang/user/assign-resource-role/) |
| Give a set of users the same access | [Manage groups with the Erlang SDK](/sdk/erlang/groups/) |
| Read every page of a list | [Lists and pagination](/sdk/erlang/lists-and-pagination/) |
| Write many objects in one request | [Bulk operations](/sdk/erlang/bulk-operations/) |
| Use the queries that only a container PDP serves | [Container PDP queries](/sdk/erlang/container-pdp-queries/) |
| Ask for decisions in the format of the OpenID AuthZEN API | [AuthZEN API](/sdk/erlang/authzen/) |
| Manage projects, environments, and API keys, and read audit logs | [Environment administration](/sdk/erlang/environment-administration/) |
| Use access requests, operation approvals, and Policy Guards | [Early access features](/sdk/erlang/early-access/) |
| Test your code without a PDP | [Test code that uses the Erlang SDK](/sdk/erlang/testing/) |
| Find the cause of an error message | [Troubleshoot the Erlang SDK](/sdk/erlang/troubleshooting/) |
| Find the function for an operation | [Reference of calls](/sdk/erlang/reference-of-calls/) |
| Move an application from the `openapi` application | [Upgrade the Erlang SDK to version 1](/sdk/erlang/upgrade-to-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Erlang SDK API reference](https://permitio.hexdocs.pm/): every module and function.
- [Compare SDK features by language](/sdk/sdks-overview/).
