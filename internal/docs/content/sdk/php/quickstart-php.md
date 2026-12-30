path: /sdk/php/quickstart-php/
title: Check permissions with the PHP SDK

# Check permissions with the PHP SDK

Connect a PHP application to Permit.io, sync a user, and call `$permit->check()` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from PHP code. It describes version 1 of the `permitio/permit-php` package. At the end, a PHP app returns an allow or deny result for each request, and the check appears in the Permit audit log.

## What the PHP SDK needs

| What | Version | How to check |
| --- | --- | --- |
| PHP | 8.3 or later, in a 64-bit build | `php -v`, and `php -r 'echo PHP_INT_SIZE;'` prints `8` |
| PHP extensions | `curl` and `json` | `php -m` lists both |
| [Composer](https://getcomposer.org/) | 2 | `composer --version` |

The package installs no other package. On Debian and Ubuntu, the extension `curl` is a package of its own, such as `php8.4-curl`. For an installation that fails, see [Installation problems](/sdk/php/troubleshooting/#installation).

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

## 3. Install the PHP SDK and check permissions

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

## 4. Run the whole program

This program has all the steps in one file. It syncs the user `john@permit.io`, assigns the role `admin` in the tenant `default`, and asks the PDP about John and about `jane@permit.io`, who has no role there. Save it as `first-check.php`, next to the `vendor` folder:

```php
<?php

declare(strict_types=1);

require __DIR__ . '/vendor/autoload.php';

use Permit\Exception\PermitException;
use Permit\Model\UserCreate;
use Permit\Model\UserRoleCreate;
use Permit\Permit;

$permit = new Permit(pdpUrl: 'http://localhost:7766');
$admin = new UserRoleCreate('admin', tenant: 'default');

try {
    $permit->users()->sync(new UserCreate('john@permit.io', email: 'john@permit.io'));
    $permit->users()->assignRole('john@permit.io', $admin);
    foreach (['john@permit.io', 'jane@permit.io'] as $user) {
        $permitted = $permit->check($user, 'create', 'document');
        echo $user, $permitted ? ' can' : ' cannot', " create a document\n";
    }
} catch (PermitException $e) {
    echo "No access, because a call failed: {$e->getMessage()}\n";
    exit(1);
}
```

Set the API key and run it:

```bash
export PERMIT_API_KEY='<YOUR_API_KEY>'
php first-check.php
```

When the role assignment has reached the PDP, the program prints:

```text
john@permit.io can create a document
jane@permit.io cannot create a document
```

The first run can print `cannot` for John, because Permit sends the role assignment to the PDP after `assignRole()` returns. Run the program again after a few seconds.

If the PDP doesn't run, no user gets access, and the program prints one line that starts with `No access, because a call failed: check: no reply from the PDP at http://localhost:7766`. The end of the line says what to check. The program then ends with exit code 1.

## 5. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## If the check says no

`false` means that the PDP answered, and that the policy doesn't allow the action. These are the usual causes:

| Cause | What to do |
| --- | --- |
| The PDP doesn't have the role assignment yet. | Wait a few seconds and run the check again. |
| The keys differ, such as `John@permit.io` and `john@permit.io`. | Compare the user, the action, and the resource with the entry in the audit log. |
| The role is in another tenant. A check without a tenant asks about the tenant `default`. | Name the tenant: `new CheckResource('document', tenant: 'acme-corp')`. |
| The role has no permission for the action. | Add `document:create` to the role in the Policy Editor of the Permit dashboard. |
| The API key belongs to another environment than the policy that you see in the dashboard. | Copy the API key of that environment, and give it to the program and to the PDP. |

A container PDP that runs with another API key than the program doesn't answer `false`. It refuses the check with status 401 or 403, and the program prints a line that starts with `No access, because a call failed: check: status`. Give both the same API key.

For more causes of `false` and how to find yours, see [A check returns false](/sdk/php/troubleshooting/#denied). If `new Permit()` or a call throws, look up the message in [Troubleshoot the PHP SDK](/sdk/php/troubleshooting/).

## Use the PHP SDK in your application

1. **Share one client.** Create the client once, or let your framework do it. See [Use the PHP SDK in Laravel and Symfony](/sdk/php/web-frameworks/).
2. **Sync users.** Call `$permit->users()->sync()` when a user signs up or signs in. See [Sync a user when they sign in](/sdk/php/users-and-roles/#sync-a-user).
3. **Create a tenant for each customer,** and assign roles in it. See [Set up a customer](/sdk/php/users-and-roles/#customer).
4. **Check before each action.** Take the user from the session, and the tenant from the record of the object in your database. Answer with HTTP 403 when the check returns `false`.
5. **Deny when a check throws.** Answer with HTTP 503 and log the message. See [Deny access when a check fails](/sdk/php/errors-and-retries/#deny-on-failure).
6. **Test the denial.** Write one test for a user who may not do the action, and one for a PDP that doesn't answer. See [Test code that uses the PHP SDK](/sdk/php/testing/).

## PHP SDK pages by task

| Task | Page |
| --- | --- |
| Set URLs, timeouts, the API key scope, certificates, and logging | [Configure the PHP SDK](/sdk/php/configuration/) |
| Protect routes, controllers, and queued jobs in Laravel or Symfony | [Use the PHP SDK in Laravel and Symfony](/sdk/php/web-frameworks/) |
| Check many objects, list a user's permissions, or find who has access | [Permission checks with the PHP SDK](/sdk/php/permission-checks/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the PHP SDK](/sdk/php/errors-and-retries/) |
| Create users, tenants, roles, and resources from code | [Manage users and roles with the PHP SDK](/sdk/php/users-and-roles/) |
| Look up one call | [Sync a user](/sdk/php/user/sync/), [Assign a role](/sdk/php/user/assign-role/), [Create a tenant](/sdk/php/tenant/create/), [Create a role](/sdk/php/role/create/), [Create a resource](/sdk/php/resource/create/) |
| Give access to single objects, and pass it on from a folder to its documents | [Resource instances](/sdk/php/resource-instance/resource-instances/), [Relationship tuples](/sdk/php/relationship-tuple/relationship-tuples/) |
| Give a set of users the same access | [Manage user groups](/sdk/php/groups/) |
| Read every page of a list | [Lists and pagination](/sdk/php/lists-and-pagination/) |
| Write many objects in one request | [Bulk operations](/sdk/php/bulk-operations/) |
| Use the queries that only a container PDP serves | [Container PDP queries](/sdk/php/container-pdp-queries/) |
| Ask for decisions in the format of the OpenID AuthZEN API | [AuthZEN API](/sdk/php/authzen/) |
| Manage projects, environments, and API keys, and read audit logs | [Environment administration](/sdk/php/environment-administration/) |
| Use access requests, operation approvals, and Policy Guards | [Early access features](/sdk/php/early-access/) |
| Test an application without a PDP | [Test code that uses the PHP SDK](/sdk/php/testing/) |
| Find the cause of a message or of a wrong answer | [Troubleshoot the PHP SDK](/sdk/php/troubleshooting/) |
| See every method in one list | [All calls of the PHP SDK](/sdk/php/reference-of-calls/) |
| Move an application from the `dev-main` branch | [Upgrade the PHP SDK to version 1](/sdk/php/upgrade-to-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [PHP SDK API reference](https://permitio.github.io/permit-php/): every class and method.
- [Compare SDK features by language](/sdk/sdks-overview/).
