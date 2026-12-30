path: /sdk/ruby/quickstart-ruby/
title: Check permissions with the Ruby SDK

# Check permissions with the Ruby SDK

Connect a Ruby application to Permit.io, sync a user, and call `permit.check` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from Ruby code. At the end, a Ruby app returns an allow or deny result for each request, and the check appears in the Permit audit log.

You need Ruby 3.3 or later with Bundler, and the parts under Prerequisites. This page describes version 1 of the `permit-sdk` gem.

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

## 3. Install the Ruby SDK and check permissions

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

## 4. Run the whole program

This program does all the steps in one file: it saves a user, assigns a role, waits until the policy decision point (PDP) has the role, and asks for two permissions. It needs a test environment with the resource `document` and its action `create`, and with a role `admin` that grants `document:create`.

1. Save the code as `quickstart.rb`, next to your `Gemfile`:

   ```ruby
   require 'permit-sdk'

   user = 'john@permit.io'
   permit = Permit::Client.new

   begin
     result = permit.users.sync(key: user, email: user, first_name: 'John')
     puts result.created? ? "Created #{user}" : "Updated #{user}"
     permit.users.assign_role(user, role: 'admin', tenant: 'default')

     # The PDP gets the role from Permit a moment later.
     10.times do
       break if permit.check(user, 'create', 'document')

       sleep 1
     end

     %w[default acme-corp].each do |tenant|
       allowed = permit.check(user, 'create', { type: 'document', tenant: tenant })
       puts "create a document in #{tenant}: #{allowed ? 'allowed' : 'denied'}"
     end
   rescue Permit::Error => e
     abort "Failed: #{e.message}"
   end
   ```
2. Set the API key and the URL of the PDP. The client reads both variables:

   ```bash
   export PERMIT_API_KEY='<YOUR_API_KEY>'
   export PERMIT_PDP_URL='http://localhost:7766'
   ```

   For the Cloud PDP, set `PERMIT_PDP_URL` to `https://cloudpdp.api.permit.io`.
3. Run the program:

   ```bash
   bundle exec ruby quickstart.rb
   ```

The program prints:

```text
Created john@permit.io
create a document in default: allowed
create a document in acme-corp: denied
```

A second run prints `Updated john@permit.io` in the first line. The last line is `denied`, because John has the role in the tenant `default` only. A role in one tenant gives no access in another one.

| Line of the program | What it does |
| --- | --- |
| `Permit::Client.new` | Creates the client. It sends nothing. |
| `permit.users.sync` | Creates the user in Permit, or updates the user with this key. |
| `permit.users.assign_role` | Gives the user the role in one tenant. The call also succeeds when the user has the role. |
| `10.times` | Asks up to ten times, because a check right after the assignment can still be denied. An application doesn't need this loop. If you check right after a write, see [Facts through the PDP](/sdk/ruby/configuration/#facts-via-pdp). |
| `rescue Permit::Error` | Ends the program when a call fails. A failed check never counts as allowed. |

### Create the policy in code

If your test environment has the role `admin` and no resource `document`, this program creates the resource and gives the permission to the role. You can also create them in the Policy Editor of the Permit dashboard:

```ruby
require 'permit-sdk'

permit = Permit::Client.new

permit.resources.create(key: 'document', name: 'Document', actions: { create: {}, read: {} })
role = permit.roles.assign_permissions('admin', ['document:create'])
puts "#{role.key}: #{role.permissions.join(', ')}"
```

When the role had no permissions before, the program prints:

```text
admin: document:create
```

If the resource exists, the first call raises a `Permit::ConflictError`. See [Create resources and roles](/sdk/ruby/users-and-roles/#resources-and-roles).

### If the check says no

`denied` is an answer of the PDP, so the connection works. Compare the check with the policy:

| Question | Where to look |
| --- | --- |
| Does the user have the role in this tenant? | The **Directory** screen of the Permit dashboard, or [`permit.users.get_assigned_roles`](/sdk/ruby/user/get-assigned-roles/) |
| Does the role grant the action on the resource? | The Policy Editor of the Permit dashboard. The check sends the keys, such as `create`, and not the names. |
| Does the API key belong to the environment whose policy you see in the dashboard? | Copy the API key of that environment, and give it to the program and to the container. A container PDP with another API key doesn't answer `denied`: the check fails with status 401 or 403. |
| Does the rule depend on attributes? | The Cloud PDP ignores attribute-based access control (ABAC) rules. Use a container PDP. |

For a program that compares the roles in Permit with those in the PDP, see [A check returns false](/sdk/ruby/troubleshooting/#denied).

### If the program fails

| Message | Fix |
| --- | --- |
| `There is no API key. Pass api_key, or set PERMIT_API_KEY.` | Set the variable in the shell that runs the program. |
| `get_api_key_scope: status 401.` | The API key is wrong. Copy it again. |
| `assign_role_to_user: status 404` | The role or the tenant doesn't exist in this environment. |
| `check: no reply from the PDP at http://localhost:7766` | Start the container, and compare the port with the output of `docker ps`. |
| `check: status 401` or `check: status 403` | The container runs with another API key than the program. |

For all messages, see [Troubleshoot the Ruby SDK](/sdk/ruby/troubleshooting/).

## 5. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## Ruby SDK pages by task

| Task | Page |
| --- | --- |
| Set URLs, timeouts, the API key scope, certificates, and logging | [Configure the Ruby SDK](/sdk/ruby/configuration/) |
| Check many objects, list a user's permissions, or find who has access | [Permission checks with the Ruby SDK](/sdk/ruby/permission-checks/) |
| Protect the routes of a Rails, Sinatra, or Rack application | [Check permissions in Rails, Rack, and Sinatra apps](/sdk/ruby/web-frameworks/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the Ruby SDK](/sdk/ruby/errors-and-retries/) |
| Find the cause of an error message or of a wrong decision | [Troubleshoot the Ruby SDK](/sdk/ruby/troubleshooting/) |
| Create users, tenants, roles, and resources from code | [Manage users and roles with the Ruby SDK](/sdk/ruby/users-and-roles/) |
| Save a user when they sign in | [Sync a user with the Ruby SDK](/sdk/ruby/user/sync/) |
| Give a set of users the same access | [Manage user groups with the Ruby SDK](/sdk/ruby/groups/) |
| Read every page of a list | [Lists and pagination in the Ruby SDK](/sdk/ruby/lists-and-pagination/) |
| Write many objects in one request | [Bulk operations with the Ruby SDK](/sdk/ruby/bulk-operations/) |
| Test code that checks permissions | [Test code that uses the Ruby SDK](/sdk/ruby/testing/) |
| Use the queries that only a container PDP serves | [Query a container PDP with the Ruby SDK](/sdk/ruby/container-pdp-queries/) |
| Ask for decisions in the format of the OpenID AuthZEN API | [Use the AuthZEN API with the Ruby SDK](/sdk/ruby/authzen/) |
| Manage projects, environments, and API keys, and read audit logs | [Administer an environment with the Ruby SDK](/sdk/ruby/environment-administration/) |
| Use access requests, operation approvals, and Policy Guards | [Early access APIs in the Ruby SDK](/sdk/ruby/early-access/) |
| Look up a method | [Reference of calls in the Ruby SDK](/sdk/ruby/reference-of-calls/) |
| Move an application from version 0.0.4 | [Upgrade the Ruby SDK to version 1](/sdk/ruby/upgrade-to-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Add permission checks to a Ruby on Rails app](/quick-start/rails/).
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Ruby SDK API reference](https://permitio.github.io/permit-ruby/): every class and method.
- [Compare SDK features by language](/sdk/sdks-overview/).
