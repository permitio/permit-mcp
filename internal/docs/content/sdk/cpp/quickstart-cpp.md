path: /sdk/cpp/quickstart-cpp/
title: Check permissions with the C++ SDK

# Check permissions with the C++ SDK

Connect a C++ application to Permit.io, sync a user, and call `client.check()` to allow or deny an action. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from C++ code. At the end, a C++ program reports an allow or deny result for a user, and the check appears in the Permit audit log.

You also need a compiler for C++17, CMake 3.22 or later, and libcurl 7.87.0 or later. For the systems that the SDK is tested on, see [Systems and libcurl](/sdk/cpp/configuration/#systems).

The examples use a resource `document` with the action `create`, and a role `admin` that can create documents. If your environment doesn't have them, install the SDK in step 3, and then run the program in Create the policy from code.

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

## 3. Install the C++ SDK and check permissions

The SDK reads the API key from the environment variable `PERMIT_API_KEY`. Set it in the terminal in which you run the programs of this page. Replace `<YOUR_API_KEY>` with the key from step 1:

```bash
export PERMIT_API_KEY=<YOUR_API_KEY>
```

In PowerShell on Windows, use `$env:PERMIT_API_KEY = "<YOUR_API_KEY>"`.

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

### Create the policy from code

You can create the resource and the role in the [Policy Editor](https://app.permit.io/policy-editor) of the Permit dashboard, or with this program. Save it as `setup.cpp` next to `main.cpp`:

```cpp
#include <exception>
#include <iostream>
#include <map>
#include <string>
#include <vector>

#include <permit/permit.h>

int main() {
  try {
    const permit::Client client;  // reads PERMIT_API_KEY
    const std::map<std::string, permit::ActionBlockEditable> actions = {{"create", {}},
                                                                        {"read", {}}};
    try {
      client.resources().create(permit::ResourceCreate("document", "Document", actions));
      std::cout << "Created the resource document\n";
    } catch (const permit::ConflictError&) {
      std::cout << "The resource document exists already\n";
    }

    const std::vector<std::string> permissions = {"document:create"};
    permit::RoleCreate admin("admin", "Admin");
    admin.permissions = permissions;
    try {
      client.roles().create(admin);
      std::cout << "Created the role admin\n";
    } catch (const permit::ConflictError&) {
      client.roles().assign_permissions("admin", permissions);
      std::cout << "The role admin exists already, and can create documents\n";
    }
  } catch (const std::exception& error) {
    std::cerr << error.what() << '\n';
    return 1;
  }
}
```

Add the program to the end of `CMakeLists.txt`:

```cmake
add_executable(setup setup.cpp)
target_link_libraries(setup PRIVATE Permit::Permit)
```

Build it, and run it once:

```bash
cmake -S . -B build
cmake --build build
./build/setup
```

In an environment without the resource and the role, the program prints:

```text
Created the resource document
Created the role admin
```

If `document` exists without the action `create`, the program ends with an error of the Permit API. Add the action in the Policy Editor, and run the program again.

### Run the whole path in one program

This program does every step of the quickstart. It syncs two users, assigns the role `admin` to John only, and checks both users. Replace the contents of `main.cpp`:

```cpp
#include <exception>
#include <iostream>
#include <string>

#include <permit/permit.h>

int main() {
  try {
    permit::ClientOptions options;  // reads the API key from PERMIT_API_KEY
    options.pdp_url = "http://localhost:7766";
    const permit::Client client(options);

    for (const std::string user : {"john@permit.io", "jane@permit.io"}) {
      client.users().sync(permit::UserCreate(user));
    }
    permit::UserRoleCreate admin("admin");
    admin.tenant = "default";
    client.users().assign_role("john@permit.io", admin);

    permit::Resource document("document");
    document.tenant = "default";
    for (const std::string user : {"john@permit.io", "jane@permit.io"}) {
      const bool allowed = client.check(user, "create", document);
      std::cout << user << (allowed ? " can" : " can't") << " create a document\n";
    }
  } catch (const std::exception& error) {
    std::cerr << "The program failed: " << error.what() << '\n';
    return 1;
  }
}
```

Build it with `cmake --build build`, and run `./build/permit-quickstart`:

**Output**

```text
john@permit.io can create a document
jane@permit.io can't create a document
```

The PDP gets the role a moment after `assign_role()` returns. If the first run says that John can't create a document, run the program again after a few seconds. To let the program wait for the change, use a container PDP and [Facts through the PDP](/sdk/cpp/configuration/#facts-via-pdp).

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

> **Warning: Run the SDK on a server only**
>
> The SDK sends your API key with each request. Don't put the API key into a desktop or mobile application that you give to users, because anyone who extracts the key can use its permissions.

## When the check says no

The result `false` is a decision: the PDP answered, and the policy doesn't allow the action. In your application, stop the action and tell the user, for example with HTTP status 403.

If you expected an allow, check these points in this order:

1. **The change has arrived.** Run the program again a few seconds after you assigned the role or changed the policy.
2. **The environment.** The PDP decides with the policy and the data of the environment that your API key belongs to. Check that you look at the same environment in the dashboard.
3. **The role of the user.** Open the user in the **Directory** screen of the dashboard, and check that the user has the role in the tenant that the check names. The user key in the check must be the key that you synced.
4. **The permission of the role.** In the Policy Editor, check that the role can do the action on the resource.
5. **The kind of rule.** The Cloud PDP ignores attribute-based access control (ABAC) rules. Use a container PDP for them.

The audit log entry of the check says why the PDP denied it. For the reasons, and for a program that prints what a user can do, see [A check denies a user who should have access](/sdk/cpp/troubleshooting/#denied).

## When the check throws

An exception means that there is no decision. Deny the action, and look at the message:

| The message has | What to do |
| --- | --- |
| `There is no API key` | Set `PERMIT_API_KEY` in the terminal or the service that starts the program. |
| `no reply from the PDP` | Start the PDP, and check that `pdp_url` has its address and port. |
| `status 401` or `status 403` | Copy the environment API key again. A container PDP must run with the same key. |
| `status 500` | A container PDP that started a moment ago hasn't loaded its policy yet. Wait a few seconds, and run the program again. |
| `status 404. Only the PDP container has this operation` | The call needs a container PDP. See [Container PDP queries](/sdk/cpp/container-pdp-queries/). |

For all messages, see [Troubleshoot the C++ SDK](/sdk/cpp/troubleshooting/). For the code that turns an exception into a denial, see [Handle errors and retries in the C++ SDK](/sdk/cpp/errors-and-retries/#deny-on-failure).

## C++ SDK pages by task

| Task | Page |
| --- | --- |
| Set URLs, timeouts, the API key scope, certificates, and logging, or install the SDK with vcpkg | [Configure the C++ SDK](/sdk/cpp/configuration/) |
| Check many objects, list a user's permissions, or find who has access | [Permission checks with the C++ SDK](/sdk/cpp/permission-checks/) |
| Check each request of an HTTP server | [Check permissions in a C++ web server](/sdk/cpp/web-frameworks/) |
| Tell a failed check from a denial, and control retries | [Handle errors and retries in the C++ SDK](/sdk/cpp/errors-and-retries/) |
| Create users, tenants, roles, and resources from code | [Manage users and roles with the C++ SDK](/sdk/cpp/users-and-roles/) |
| Give a whole group of users a role | [Manage user groups with the C++ SDK](/sdk/cpp/groups/) |
| Read long lists page by page, and filter them | [Lists and pagination in the C++ SDK](/sdk/cpp/lists-and-pagination/) |
| Create, change, or delete many objects in one request | [Bulk operations with the C++ SDK](/sdk/cpp/bulk-operations/) |
| Check a URL or all tenants, or read the data of a container PDP | [Query a container PDP with the C++ SDK](/sdk/cpp/container-pdp-queries/) |
| Send AuthZEN evaluations and searches | [Use the AuthZEN API with the C++ SDK](/sdk/cpp/authzen/) |
| Manage projects, environments, API keys, and PDPs | [Administer an environment with the C++ SDK](/sdk/cpp/environment-administration/) |
| Use access requests, approvals, and Policy Guards | [Early access APIs in the C++ SDK](/sdk/cpp/early-access/) |
| Test your code without a PDP | [Test code that uses the C++ SDK](/sdk/cpp/testing/) |
| Find the cause of a message or an unexpected denial | [Troubleshoot the C++ SDK](/sdk/cpp/troubleshooting/) |
| Find a call by name | [Reference of calls](/sdk/cpp/reference-of-calls/) |
| Move an application from the Qt client | [Upgrade the C++ SDK to version 1](/sdk/cpp/upgrade-to-v1/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [C++ SDK API reference](https://permitio.github.io/permit-cpp/): every class and method.
- [Compare SDK features by language](/sdk/sdks-overview/).
