path: /modeling/google-drive/
title: Model Google Drive permissions with ReBAC

# Model Google Drive permissions with ReBAC

Build a simplified [Google Drive](https://www.google.com/drive/)-style permission model in Permit.io with relationship-based access control (ReBAC): accounts, folders, and files, where access on a folder or account flows down to the files inside it. This tutorial is for developers who model hierarchical resources and want to learn ReBAC by building a working example with the API or an SDK.

## What you build

Google Drive stores, shares, and organizes files and folders. Its full permission model is described in the [Google Drive roles reference](https://developers.google.com/drive/api/guides/ref-roles). This tutorial implements a subset of that model.

### Requirements

1. **Object hierarchy.** An account contains folders and files. Folders contain files and other folders.
2. **Direct file access.** A user can be a viewer of a file, a commenter (view and comment), or an editor (view, comment, and edit).
3. **Folder-level access.** A user's access level on a folder grants the same access level on every file in the folder.
4. **Account admin access.** A user with admin access to an account gets the highest access level on every folder and file in the account.
5. **General access for everyone in the account.** A file can be shared with every member of the account that contains the file.

### Test objects

At the end of the tutorial, you check permissions against these test objects.

The resource instances:

```text
- a `2023_report` file
- a `finance` folder
- an `acme` account
```

The hierarchy:

```text
- the `2023_report` file is located within the `finance` folder
- both `file:2023_report` and `folder:finance` belong to the `acme` account.
```

The users:

```js
- John who has `viewer` access to file:2023_report // direct file access
- Jane who has `editor` access to folder:finance // folder level access
```

## Model overview

| Part | Items |
| --- | --- |
| Resources and actions | `account`: `invite-member`, `list-members`, `remove-member`. `folder`: `list-files`, `create-file`, `rename`. `file`: `read`, `comment`, `update`, `delete`. |
| Resource roles | `account#admin`, `account#member`. `folder#editor`, `folder#commenter`, `folder#viewer`. `file#editor`, `file#commenter`, `file#viewer`. |
| Relations | `folder.parent` to `folder`, `file.parent` to `folder`, `folder.account` to `account`, `file.account` to `account`, `file.account_global` to `account` |
| Role derivations | `folder#<role>` grants `file#<role>` through `parent`. `folder#editor` grants `folder#editor` on child folders through `parent`. `account#admin` grants `folder#editor` and `file#editor` through `account`. `account#member` grants `file#editor` through `account_global`. |
| Attributes | None. Every decision in this model comes from roles and relationships. |

## Prerequisites

1. A Permit.io account. See [Create a Permit account](/quickstart/#1-create-a-permit-account).
2. Your environment API key. See [Get your API key](/overview/get-api-key/).
3. Docker, to run a policy decision point (PDP) container in Check permissions.

### Set up your client

Use an SDK, or call the API directly with cURL or any other HTTP client.

**Node.js**

Install the Node.js SDK, which needs Node.js 22.13.0 or later:

```sh
npm install permitio
```

Create the client that the samples of this tutorial use:

```javascript
import { Permit } from "permitio";

const permit = new Permit({ token: "<YOUR_API_KEY>", pdp: "http://localhost:7766" });
```

For a complete program, follow the [Node.js quickstart](/sdk/nodejs/quickstart-nodejs/).

**Go**

Install the Go SDK, which needs Go 1.26.0 or later:

```bash
go get github.com/permitio/permit-golang/v2
```

Create the client that the samples of this tutorial use. Most samples also use the package `github.com/permitio/permit-golang/v2/models`:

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
```

For a complete program, follow the [Go quickstart](/sdk/golang/quickstart-golang/).

**.NET**

Install the .NET SDK, which needs .NET 10 or later:

```sh
dotnet add package Permit
```

Create the client that the samples of this tutorial use:

```csharp
using PermitSDK;

using var permit = new Permit(new PermitClientOptions { ApiKey = "<YOUR_API_KEY>" });
```

For a complete program, follow the [.NET quickstart](/sdk/dotnet/quickstart-dotnet/).

**Java**

Install the Java SDK, which needs Java 17 or later. The SDK is in the Maven repository `https://maven.permit.io`, and its dependency is on Maven Central. The Maven and Gradle snippets pin version `3.1.0`. Check the [permit-java releases](https://github.com/permitio/permit-java/releases) for later versions.

For [Maven](https://maven.apache.org/) projects, add the repositories and the dependency to your `pom.xml` file:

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

For [Gradle](https://gradle.org/) projects, add the repository and the dependency to your `build.gradle` file:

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

Create the client that the samples of this tutorial use:

```java
import io.permit.client.Permit;

Permit permit = Permit.builder()
    .apiKey("<YOUR_API_KEY>")
    .pdpUrl("http://localhost:7766")
    .build();
```

For a complete program, follow the [Java quickstart](/sdk/java/quickstart-java/).

**Python**

Install the Python SDK, which needs Python 3.11 or later:

```sh
pip install permit
```

Create the client that the samples of this tutorial use:

```python
from permit import Permit

permit = Permit(token="<YOUR_API_KEY>", pdp="http://localhost:7766")
```

For a complete program, follow the [Python quickstart](/sdk/python/quickstart-python/).

**Ruby**

Install the Ruby SDK, which needs Ruby 3.3 or later. Add the gem to your `Gemfile`, and run `bundle install`:

```ruby
gem 'permit-sdk', '~> 1.0'
```

Create the client that the samples of this tutorial use:

```ruby
require 'permit-sdk'

permit = Permit::Client.new(api_key: '<YOUR_API_KEY>', pdp_url: 'http://localhost:7766')
```

For a complete program, follow the [Ruby quickstart](/sdk/ruby/quickstart-ruby/).

**PHP**

Install the PHP SDK, which needs PHP 8.3 or later:

```bash
composer require permitio/permit-php
```

Create the client that the samples of this tutorial use:

```php
use Permit\Permit;

require __DIR__ . '/vendor/autoload.php';

$permit = new Permit(apiKey: '<YOUR_API_KEY>', pdpUrl: 'http://localhost:7766');
```

For a complete program, follow the [PHP quickstart](/sdk/php/quickstart-php/).

**Erlang**

Install the Erlang SDK, which needs Erlang/OTP 27.3.4 or later. Add the package to your `rebar.config`:

```erlang
{deps, [{permitio, "~> 1.0"}]}.
```

Run `rebar3 shell --apps permitio`, and create the client that the samples of this tutorial use:

```erlang
{ok, Permit} = permitio:start_link(#{
    api_key => ~"<YOUR_API_KEY>",
    pdp_url => ~"http://localhost:7766"
}).
```

To use the client in an application, follow the [Erlang quickstart](/sdk/erlang/quickstart-erlang/).

**C++**

The C++ SDK needs C++17, CMake 3.22 or later, and libcurl 7.87.0 or later. To add it to your `CMakeLists.txt`, follow the [C++ quickstart](/sdk/cpp/quickstart-cpp/).

Create the client that the samples of this tutorial use:

```cpp
#include <iostream>

#include <permit/permit.h>

permit::ClientOptions options;
options.api_key = "<YOUR_API_KEY>";
options.pdp_url = "http://localhost:7766";
const permit::Client client(options);
```

Put the statements into a function, such as `main()`.

**cURL**

To call the API with cURL or Postman, set these environment variables:

```bash
export permit_project="<your-project-key>" # for example: the `default` project
export permit_env="<your-environment-key>" # for example: the `dev` environment
export permit_sdk_api_key="<your-api-key>" # for example: `permit_key_...`
```

Use an environment API key. See [Get your API key](/overview/get-api-key/).

In Node.js and Python, run the `await` calls inside an async function. Some samples start with the imports that they need. In a program, put these lines at the top of the file.

## Model the resource graph

### Define resources and roles

#### Resources

A **resource** in Permit is a type of object you enforce permissions on. Each resource has a set of actions that a user can perform on it.

Permit ReBAC models resources as a graph. Each resource type is a node, and **relations** are the edges between resource types.

This tutorial defines three resources:

```text
- Account
- Folder
- File
```

#### Resource roles

Each resource type defines its own roles. A **resource role** is an access level (a set of permissions) that you grant on instances of one resource type.

The notation `Folder#editor` means the resource role with key `editor` on the resource type with key `Folder`.

This tutorial defines these resource roles:

```text
- Account#admin
- Account#member

- Folder#editor
- Folder#commenter
- Folder#viewer

- File#editor
- File#commenter
- File#viewer
```

#### Create the Account resource

The `account` resource type represents an organization's Google Drive account. Later in the tutorial, you create an instance of this type for the fictional company ACME, Inc. The request creates the resource, its actions, and its roles in one call.

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "account",
    "name": "Account",
    "actions": {
        "invite-member": {},
        "list-members": {},
        "remove-member": {}
    },
    "roles": {
        "admin": {
            "name": "Admin",
            "permissions": [
				"invite-member",
				"list-members",
				"remove-member"
			]
        },
        "member": {
            "name": "Member",
            "permissions": [
				"list-members"
			]
        }
    }
  }'
```

**Node.js**

```javascript
await permit.api.resources.create(
    {
        "key": "account",
        "name": "Account",
        "actions": {
            "invite-member": {},
            "list-members": {},
            "remove-member": {}
        },
        "roles": {
            "admin": {
                "name": "Admin",
                "permissions": [
                    "invite-member",
                    "list-members",
                    "remove-member"
                ]
            },
            "member": {
                "name": "Member",
                "permissions": [
                    "list-members"
                ]
            }
        }
    }
)
```

**Go**

```go
account := models.ResourceCreate{
	Key:  "account",
	Name: "Account",
	Actions: map[string]models.ActionBlockEditable{
		"invite-member": {},
		"list-members":  {},
		"remove-member": {},
	},
	Roles: map[string]models.RoleBlockEditable{
		"admin": {
			Name:        "Admin",
			Permissions: []string{"invite-member", "list-members", "remove-member"},
		},
		"member": {Name: "Member", Permissions: []string{"list-members"}},
	},
}
if _, err := client.Resources.Create(ctx, account); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.Resources.CreateAsync(
    new ResourceCreate
    {
        Key = "account",
        Name = "Account",
        Actions = new Dictionary<string, ActionBlockEditable>
        {
            ["invite-member"] = new(),
            ["list-members"] = new(),
            ["remove-member"] = new(),
        },
        Roles = new Dictionary<string, RoleBlockEditable>
        {
            ["admin"] = new()
            {
                Name = "Admin",
                Permissions = ["invite-member", "list-members", "remove-member"],
            },
            ["member"] = new() { Name = "Member", Permissions = ["list-members"] },
        },
    }
);
```

**Java**

```java
import io.permit.client.model.ActionBlockEditable;
import io.permit.client.model.ResourceCreate;
import io.permit.client.model.RoleBlockEditable;
import java.util.List;
import java.util.Map;

ResourceCreate account = ResourceCreate.builder("account", "Account", Map.of(
        "invite-member", ActionBlockEditable.builder().build(),
        "list-members", ActionBlockEditable.builder().build(),
        "remove-member", ActionBlockEditable.builder().build()))
    .roles(Map.of(
        "admin", RoleBlockEditable.builder("Admin")
            .permissions(List.of("invite-member", "list-members", "remove-member"))
            .build(),
        "member", RoleBlockEditable.builder("Member")
            .permissions(List.of("list-members"))
            .build()))
    .build();
permit.resources().create(account);
```

**Python**

```python
await permit.api.resources.create(
    {
        "key": "account",
        "name": "Account",
        "actions": {
            "invite-member": {},
            "list-members": {},
            "remove-member": {}
        },
        "roles": {
            "admin": {
                "name": "Admin",
                "permissions": [
                    "invite-member",
                    "list-members",
                    "remove-member"
                ]
            },
            "member": {
                "name": "Member",
                "permissions": [
                    "list-members"
                ]
            }
        }
    }
)
```

**Ruby**

```ruby
permit.resources.create(
  key: 'account',
  name: 'Account',
  actions: { 'invite-member': {}, 'list-members': {}, 'remove-member': {} },
  roles: {
    admin: { name: 'Admin', permissions: %w[invite-member list-members remove-member] },
    member: { name: 'Member', permissions: ['list-members'] }
  }
)
```

**PHP**

```php
use Permit\Model\ActionBlockEditable;
use Permit\Model\ResourceCreate;
use Permit\Model\RoleBlockEditable;

$permit->resources()->create(new ResourceCreate(
    'account',
    'Account',
    actions: [
        'invite-member' => new ActionBlockEditable(),
        'list-members' => new ActionBlockEditable(),
        'remove-member' => new ActionBlockEditable(),
    ],
    roles: [
        'admin' => new RoleBlockEditable(
            'Admin',
            permissions: ['invite-member', 'list-members', 'remove-member'],
        ),
        'member' => new RoleBlockEditable('Member', permissions: ['list-members']),
    ],
));
```

**Erlang**

```erlang
{ok, _} = permitio_resources:create(Permit, #{
    key => ~"account",
    name => ~"Account",
    actions => #{~"invite-member" => #{}, ~"list-members" => #{}, ~"remove-member" => #{}},
    roles => #{
        admin => #{
            name => ~"Admin",
            permissions => [~"invite-member", ~"list-members", ~"remove-member"]
        },
        member => #{name => ~"Member", permissions => [~"list-members"]}
    }
}).
```

**C++**

```cpp
permit::RoleBlockEditable account_admin("Admin");
account_admin.permissions = {"invite-member", "list-members", "remove-member"};

permit::RoleBlockEditable account_member("Member");
account_member.permissions = {"list-members"};

permit::ResourceCreate account(
    "account", "Account", {{"invite-member", {}}, {"list-members", {}}, {"remove-member", {}}});
account.roles = {{"admin", account_admin}, {"member", account_member}};
client.resources().create(account);
```

The `account` resource has three actions: `invite-member`, `list-members`, and `remove-member`. The `admin` role has all three actions. The `member` role has only `list-members`.

#### Create the Folder resource

The `folder` resource has the actions `list-files`, `create-file`, and `rename`, and the roles `editor`, `commenter`, and `viewer`.

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "folder",
    "name": "Folder",
    "actions": {
        "list-files": {},
        "create-file": {},
        "rename": {}
    },
    "roles": {
        "editor": {
            "name": "Editor",
            "permissions": [
				"list-files",
				"create-file",
				"rename"
			]
        },
        "commenter": {
            "name": "Commenter",
            "permissions": [
				"list-files"
			]
        },
        "viewer": {
            "name": "Viewer",
            "permissions": [
				"list-files"
			]
        }
    }
  }'
```

**Node.js**

```javascript
await permit.api.resources.create(
    {
        "key": "folder",
        "name": "Folder",
        "actions": {
            "list-files": {},
            "create-file": {},
            "rename": {},
        },
        "roles": {
            "editor": {
                "name": "Editor",
                "permissions": [
                    "list-files",
                    "create-file",
                    "rename",
                ],
            },
            "commenter": {
                "name": "Commenter",
                "permissions": [
                    "list-files",
                ],
            },
            "viewer": {
                "name": "Viewer",
                "permissions": [
                    "list-files",
                ],
            },
        },
    }
)
```

**Go**

```go
folder := models.ResourceCreate{
	Key:  "folder",
	Name: "Folder",
	Actions: map[string]models.ActionBlockEditable{
		"list-files":  {},
		"create-file": {},
		"rename":      {},
	},
	Roles: map[string]models.RoleBlockEditable{
		"editor":    {Name: "Editor", Permissions: []string{"list-files", "create-file", "rename"}},
		"commenter": {Name: "Commenter", Permissions: []string{"list-files"}},
		"viewer":    {Name: "Viewer", Permissions: []string{"list-files"}},
	},
}
if _, err := client.Resources.Create(ctx, folder); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.Resources.CreateAsync(
    new ResourceCreate
    {
        Key = "folder",
        Name = "Folder",
        Actions = new Dictionary<string, ActionBlockEditable>
        {
            ["list-files"] = new(),
            ["create-file"] = new(),
            ["rename"] = new(),
        },
        Roles = new Dictionary<string, RoleBlockEditable>
        {
            ["editor"] = new()
            {
                Name = "Editor",
                Permissions = ["list-files", "create-file", "rename"],
            },
            ["commenter"] = new() { Name = "Commenter", Permissions = ["list-files"] },
            ["viewer"] = new() { Name = "Viewer", Permissions = ["list-files"] },
        },
    }
);
```

**Java**

```java
import io.permit.client.model.ActionBlockEditable;
import io.permit.client.model.ResourceCreate;
import io.permit.client.model.RoleBlockEditable;
import java.util.List;
import java.util.Map;

ResourceCreate folder = ResourceCreate.builder("folder", "Folder", Map.of(
        "list-files", ActionBlockEditable.builder().build(),
        "create-file", ActionBlockEditable.builder().build(),
        "rename", ActionBlockEditable.builder().build()))
    .roles(Map.of(
        "editor", RoleBlockEditable.builder("Editor")
            .permissions(List.of("list-files", "create-file", "rename"))
            .build(),
        "commenter", RoleBlockEditable.builder("Commenter")
            .permissions(List.of("list-files"))
            .build(),
        "viewer", RoleBlockEditable.builder("Viewer")
            .permissions(List.of("list-files"))
            .build()))
    .build();
permit.resources().create(folder);
```

**Python**

```python
await permit.api.resources.create(
    {
        "key": "folder",
        "name": "Folder",
        "actions": {
            "list-files": {},
            "create-file": {},
            "rename": {},
        },
        "roles": {
            "editor": {
                "name": "Editor",
                "permissions": [
                    "list-files",
                    "create-file",
                    "rename",
                ],
            },
            "commenter": {
                "name": "Commenter",
                "permissions": [
                    "list-files",
                ],
            },
            "viewer": {
                "name": "Viewer",
                "permissions": [
                    "list-files",
                ],
            },
        },
    }
)
```

**Ruby**

```ruby
permit.resources.create(
  key: 'folder',
  name: 'Folder',
  actions: { 'list-files': {}, 'create-file': {}, rename: {} },
  roles: {
    editor: { name: 'Editor', permissions: %w[list-files create-file rename] },
    commenter: { name: 'Commenter', permissions: ['list-files'] },
    viewer: { name: 'Viewer', permissions: ['list-files'] }
  }
)
```

**PHP**

```php
use Permit\Model\ActionBlockEditable;
use Permit\Model\ResourceCreate;
use Permit\Model\RoleBlockEditable;

$permit->resources()->create(new ResourceCreate(
    'folder',
    'Folder',
    actions: [
        'list-files' => new ActionBlockEditable(),
        'create-file' => new ActionBlockEditable(),
        'rename' => new ActionBlockEditable(),
    ],
    roles: [
        'editor' => new RoleBlockEditable(
            'Editor',
            permissions: ['list-files', 'create-file', 'rename'],
        ),
        'commenter' => new RoleBlockEditable('Commenter', permissions: ['list-files']),
        'viewer' => new RoleBlockEditable('Viewer', permissions: ['list-files']),
    ],
));
```

**Erlang**

```erlang
{ok, _} = permitio_resources:create(Permit, #{
    key => ~"folder",
    name => ~"Folder",
    actions => #{~"list-files" => #{}, ~"create-file" => #{}, ~"rename" => #{}},
    roles => #{
        editor => #{name => ~"Editor", permissions => [~"list-files", ~"create-file", ~"rename"]},
        commenter => #{name => ~"Commenter", permissions => [~"list-files"]},
        viewer => #{name => ~"Viewer", permissions => [~"list-files"]}
    }
}).
```

**C++**

```cpp
permit::RoleBlockEditable folder_editor("Editor");
folder_editor.permissions = {"list-files", "create-file", "rename"};

permit::RoleBlockEditable folder_commenter("Commenter");
folder_commenter.permissions = {"list-files"};

permit::RoleBlockEditable folder_viewer("Viewer");
folder_viewer.permissions = {"list-files"};

permit::ResourceCreate folder(
    "folder", "Folder", {{"list-files", {}}, {"create-file", {}}, {"rename", {}}});
folder.roles = {
    {"editor", folder_editor},
    {"commenter", folder_commenter},
    {"viewer", folder_viewer},
};
client.resources().create(folder);
```

The `folder#commenter` and `folder#viewer` roles have the same permissions. They differ after you add role derivations in Propagate folder permissions to files, where each one grants a different role on files.

#### Create the File resource

The `file` resource has the actions `read`, `comment`, `update`, and `delete`. The `editor` role has all four, `commenter` has `read` and `comment`, and `viewer` has `read`.

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "file",
    "name": "File",
    "actions": {
        "read": {},
        "comment": {},
        "update": {},
        "delete": {}
    },
    "roles": {
        "editor": {
            "name": "Editor",
            "permissions": [
				"read",
				"comment",
				"update",
				"delete"
			]
        },
        "commenter": {
            "name": "Commenter",
            "permissions": [
				"read",
				"comment"
			]
        },
        "viewer": {
            "name": "Viewer",
            "permissions": [
				"read"
			]
        }
    }
  }'
```

**Node.js**

```javascript
await permit.api.resources.create(
    {
        "key": "file",
        "name": "File",
        "actions": {
            "read": {},
            "comment": {},
            "update": {},
            "delete": {},
        },
        "roles": {
            "editor": {
                "name": "Editor",
                "permissions": [
                    "read",
                    "comment",
                    "update",
                    "delete",
                ],
            },
            "commenter": {
                "name": "Commenter",
                "permissions": [
                    "read",
                    "comment",
                ],
            },
            "viewer": {
                "name": "Viewer",
                "permissions": [
                    "read",
                ],
            },
        },
    }
)
```

**Go**

```go
file := models.ResourceCreate{
	Key:  "file",
	Name: "File",
	Actions: map[string]models.ActionBlockEditable{
		"read":    {},
		"comment": {},
		"update":  {},
		"delete":  {},
	},
	Roles: map[string]models.RoleBlockEditable{
		"editor":    {Name: "Editor", Permissions: []string{"read", "comment", "update", "delete"}},
		"commenter": {Name: "Commenter", Permissions: []string{"read", "comment"}},
		"viewer":    {Name: "Viewer", Permissions: []string{"read"}},
	},
}
if _, err := client.Resources.Create(ctx, file); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.Resources.CreateAsync(
    new ResourceCreate
    {
        Key = "file",
        Name = "File",
        Actions = new Dictionary<string, ActionBlockEditable>
        {
            ["read"] = new(),
            ["comment"] = new(),
            ["update"] = new(),
            ["delete"] = new(),
        },
        Roles = new Dictionary<string, RoleBlockEditable>
        {
            ["editor"] = new()
            {
                Name = "Editor",
                Permissions = ["read", "comment", "update", "delete"],
            },
            ["commenter"] = new() { Name = "Commenter", Permissions = ["read", "comment"] },
            ["viewer"] = new() { Name = "Viewer", Permissions = ["read"] },
        },
    }
);
```

**Java**

```java
import io.permit.client.model.ActionBlockEditable;
import io.permit.client.model.ResourceCreate;
import io.permit.client.model.RoleBlockEditable;
import java.util.List;
import java.util.Map;

ResourceCreate file = ResourceCreate.builder("file", "File", Map.of(
        "read", ActionBlockEditable.builder().build(),
        "comment", ActionBlockEditable.builder().build(),
        "update", ActionBlockEditable.builder().build(),
        "delete", ActionBlockEditable.builder().build()))
    .roles(Map.of(
        "editor", RoleBlockEditable.builder("Editor")
            .permissions(List.of("read", "comment", "update", "delete"))
            .build(),
        "commenter", RoleBlockEditable.builder("Commenter")
            .permissions(List.of("read", "comment"))
            .build(),
        "viewer", RoleBlockEditable.builder("Viewer")
            .permissions(List.of("read"))
            .build()))
    .build();
permit.resources().create(file);
```

**Python**

```python
await permit.api.resources.create(
    {
        "key": "file",
        "name": "File",
        "actions": {
            "read": {},
            "comment": {},
            "update": {},
            "delete": {},
        },
        "roles": {
            "editor": {
                "name": "Editor",
                "permissions": [
                    "read",
                    "comment",
                    "update",
                    "delete",
                ],
            },
            "commenter": {
                "name": "Commenter",
                "permissions": [
                    "read",
                    "comment",
                ],
            },
            "viewer": {
                "name": "Viewer",
                "permissions": [
                    "read",
                ],
            },
        },
    }
)
```

**Ruby**

```ruby
permit.resources.create(
  key: 'file',
  name: 'File',
  actions: { read: {}, comment: {}, update: {}, delete: {} },
  roles: {
    editor: { name: 'Editor', permissions: %w[read comment update delete] },
    commenter: { name: 'Commenter', permissions: %w[read comment] },
    viewer: { name: 'Viewer', permissions: ['read'] }
  }
)
```

**PHP**

```php
use Permit\Model\ActionBlockEditable;
use Permit\Model\ResourceCreate;
use Permit\Model\RoleBlockEditable;

$permit->resources()->create(new ResourceCreate(
    'file',
    'File',
    actions: [
        'read' => new ActionBlockEditable(),
        'comment' => new ActionBlockEditable(),
        'update' => new ActionBlockEditable(),
        'delete' => new ActionBlockEditable(),
    ],
    roles: [
        'editor' => new RoleBlockEditable(
            'Editor',
            permissions: ['read', 'comment', 'update', 'delete'],
        ),
        'commenter' => new RoleBlockEditable('Commenter', permissions: ['read', 'comment']),
        'viewer' => new RoleBlockEditable('Viewer', permissions: ['read']),
    ],
));
```

**Erlang**

```erlang
{ok, _} = permitio_resources:create(Permit, #{
    key => ~"file",
    name => ~"File",
    actions => #{read => #{}, comment => #{}, update => #{}, delete => #{}},
    roles => #{
        editor => #{name => ~"Editor", permissions => [~"read", ~"comment", ~"update", ~"delete"]},
        commenter => #{name => ~"Commenter", permissions => [~"read", ~"comment"]},
        viewer => #{name => ~"Viewer", permissions => [~"read"]}
    }
}).
```

**C++**

```cpp
permit::RoleBlockEditable file_editor("Editor");
file_editor.permissions = {"read", "comment", "update", "delete"};

permit::RoleBlockEditable file_commenter("Commenter");
file_commenter.permissions = {"read", "comment"};

permit::RoleBlockEditable file_viewer("Viewer");
file_viewer.permissions = {"read"};

permit::ResourceCreate file(
    "file", "File", {{"read", {}}, {"comment", {}}, {"update", {}}, {"delete", {}}});
file.roles = {{"editor", file_editor}, {"commenter", file_commenter}, {"viewer", file_viewer}};
client.resources().create(file);
```

### Define relations

A **relation** is a type of edge between two resource types. A relation called `parent` from `File` to `Folder` lets you create **relationship tuples** of that type between a file instance and a folder instance. The relation is the type, and each relationship tuple is one instance of it.

Example relation:

```text
File -> parent -> Folder
```

Example of a relationship tuple of this type:

```text
(Folder:soc2, parent, File:access-control-policy)
```

This tutorial defines four relations first, and adds a fifth (`account_global`) in section 5:

```js
Folder.account -> Account // relation from folder to its parent account
File.account -> Account // relation from file to its parent account
Folder.parent -> Folder // relation from folder to its parent folder
File.parent -> Folder // relation from file to its parent folder
```

> **Info: The direction of relations/relationships**
>
> A relation points **from the object resource to the subject resource**. A relationship tuple reads in the reverse direction, **from the subject to the object**.

#### File -> parent -> Folder

The `parent` relation links a file to the folder that contains it. You define a relation on the object resource type.

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/relations \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "parent",
    "name": "Parent",
    "subject_resource": "folder"
  }'
```

**Node.js**

```javascript
await permit.api.resourceRelations.create("file", {
  key: "parent",
  name: "Parent",
  subject_resource: "folder",
});
```

**Go**

```go
fileParent := models.RelationCreate{
	Key:             "parent",
	Name:            "Parent",
	SubjectResource: "folder",
}
if _, err := client.ResourceRelations.Create(ctx, "file", fileParent); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRelations.CreateAsync(
    "file",
    new RelationCreate { Key = "parent", Name = "Parent", SubjectResource = "folder" }
);
```

**Java**

```java
import io.permit.client.model.RelationCreate;

permit.resourceRelations().create(
    "file", RelationCreate.builder("parent", "Parent", "folder").build());
```

**Python**

```python
await permit.api.resource_relations.create(
    "file",
    {
        "key": "parent",
        "name": "Parent",
        "subject_resource": "folder",
    }
)
```

**Ruby**

```ruby
permit.resource_relations.create(
  'file',
  key: 'parent',
  name: 'Parent',
  subject_resource: 'folder'
)
```

**PHP**

```php
use Permit\Model\RelationCreate;

$permit->resourceRelations()->create('file', new RelationCreate('parent', 'Parent', 'folder'));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_relations:create(Permit, ~"file", #{
    key => ~"parent",
    name => ~"Parent",
    subject_resource => ~"folder"
}).
```

**C++**

```cpp
const permit::RelationCreate file_parent("parent", "Parent", "folder");
client.resource_relations().create("file", file_parent);
```

The request goes to the `/relations` endpoint of the `file` resource, because a relation is always defined on the **object** resource. The request body sets `subject_resource` to the resource the relation points to.

#### Folder -> parent -> Folder

Folders can contain other folders. This `parent` relation points from the `folder` type to itself. Relationship tuples of this type link one folder instance to a different folder instance.

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/folder/relations \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "parent",
    "name": "Parent",
    "subject_resource": "folder"
  }'
```

**Node.js**

```javascript
await permit.api.resourceRelations.create("folder", {
  key: "parent",
  name: "Parent",
  subject_resource: "folder",
});
```

**Go**

```go
folderParent := models.RelationCreate{
	Key:             "parent",
	Name:            "Parent",
	SubjectResource: "folder",
}
if _, err := client.ResourceRelations.Create(ctx, "folder", folderParent); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRelations.CreateAsync(
    "folder",
    new RelationCreate { Key = "parent", Name = "Parent", SubjectResource = "folder" }
);
```

**Java**

```java
import io.permit.client.model.RelationCreate;

permit.resourceRelations().create(
    "folder", RelationCreate.builder("parent", "Parent", "folder").build());
```

**Python**

```python
await permit.api.resource_relations.create(
    "folder",
    {
        "key": "parent",
        "name": "Parent",
        "subject_resource": "folder",
    }
)
```

**Ruby**

```ruby
permit.resource_relations.create(
  'folder',
  key: 'parent',
  name: 'Parent',
  subject_resource: 'folder'
)
```

**PHP**

```php
use Permit\Model\RelationCreate;

$permit->resourceRelations()->create('folder', new RelationCreate('parent', 'Parent', 'folder'));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_relations:create(Permit, ~"folder", #{
    key => ~"parent",
    name => ~"Parent",
    subject_resource => ~"folder"
}).
```

**C++**

```cpp
const permit::RelationCreate folder_parent("parent", "Parent", "folder");
client.resource_relations().create("folder", folder_parent);
```

The next two relations link folders and files to their account.

#### Folder -> account -> Account

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/folder/relations \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "account",
    "name": "Account",
    "subject_resource": "account"
  }'
```

**Node.js**

```javascript
await permit.api.resourceRelations.create("folder", {
  key: "account",
  name: "Account",
  subject_resource: "account",
});
```

**Go**

```go
folderAccount := models.RelationCreate{
	Key:             "account",
	Name:            "Account",
	SubjectResource: "account",
}
if _, err := client.ResourceRelations.Create(ctx, "folder", folderAccount); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRelations.CreateAsync(
    "folder",
    new RelationCreate { Key = "account", Name = "Account", SubjectResource = "account" }
);
```

**Java**

```java
import io.permit.client.model.RelationCreate;

permit.resourceRelations().create(
    "folder", RelationCreate.builder("account", "Account", "account").build());
```

**Python**

```python
await permit.api.resource_relations.create(
    "folder",
    {
        "key": "account",
        "name": "Account",
        "subject_resource": "account",
    }
)
```

**Ruby**

```ruby
permit.resource_relations.create(
  'folder',
  key: 'account',
  name: 'Account',
  subject_resource: 'account'
)
```

**PHP**

```php
use Permit\Model\RelationCreate;

$permit->resourceRelations()->create('folder', new RelationCreate('account', 'Account', 'account'));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_relations:create(Permit, ~"folder", #{
    key => ~"account",
    name => ~"Account",
    subject_resource => ~"account"
}).
```

**C++**

```cpp
const permit::RelationCreate folder_account("account", "Account", "account");
client.resource_relations().create("folder", folder_account);
```

#### File -> account -> Account

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/relations \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "account",
    "name": "Account",
    "subject_resource": "account"
  }'
```

**Node.js**

```javascript
await permit.api.resourceRelations.create("file", {
  key: "account",
  name: "Account",
  subject_resource: "account",
});
```

**Go**

```go
fileAccount := models.RelationCreate{
	Key:             "account",
	Name:            "Account",
	SubjectResource: "account",
}
if _, err := client.ResourceRelations.Create(ctx, "file", fileAccount); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRelations.CreateAsync(
    "file",
    new RelationCreate { Key = "account", Name = "Account", SubjectResource = "account" }
);
```

**Java**

```java
import io.permit.client.model.RelationCreate;

permit.resourceRelations().create(
    "file", RelationCreate.builder("account", "Account", "account").build());
```

**Python**

```python
await permit.api.resource_relations.create(
    "file",
    {
        "key": "account",
        "name": "Account",
        "subject_resource": "account",
    }
)
```

**Ruby**

```ruby
permit.resource_relations.create(
  'file',
  key: 'account',
  name: 'Account',
  subject_resource: 'account'
)
```

**PHP**

```php
use Permit\Model\RelationCreate;

$permit->resourceRelations()->create('file', new RelationCreate('account', 'Account', 'account'));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_relations:create(Permit, ~"file", #{
    key => ~"account",
    name => ~"Account",
    subject_resource => ~"account"
}).
```

**C++**

```cpp
const permit::RelationCreate file_account("account", "Account", "account");
client.resource_relations().create("file", file_account);
```

### The model so far

The diagram shows the schema after you create the resources and relations:

- **Resources** are black circles.
- **Resource roles** are blue circles.
- **Relations** are black arrows.

(Image: Graph of the account, folder, and file resources with their resource roles and the parent and account relations)

## Add users, instances, and role derivations

Each numbered section below implements one requirement from What you build.

### 1. Direct file access

To grant direct file access, create the user and the file instance, then assign a role on the file.

#### Create the user John

Create the user `john@acme.com`:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/users \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "john@acme.com"
  }'
```

**Node.js**

```javascript
await permit.api.users.sync({
  key: "john@acme.com",
});
```

**Go**

```go
if _, err := client.Users.Sync(ctx, models.UserCreate{Key: "john@acme.com"}); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.Users.SyncAsync(new UserCreate { Key = "john@acme.com" });
```

**Java**

```java
import io.permit.client.model.UserCreate;

permit.users().sync(UserCreate.builder("john@acme.com").build());
```

**Python**

```python
await permit.api.users.sync(
    {
        "key": "john@acme.com",
    }
)
```

**Ruby**

```ruby
permit.users.sync(key: 'john@acme.com')
```

**PHP**

```php
use Permit\Model\UserCreate;

$permit->users()->sync(new UserCreate('john@acme.com'));
```

**Erlang**

```erlang
{ok, _} = permitio_users:sync(Permit, #{key => ~"john@acme.com"}).
```

**C++**

```cpp
const permit::UserCreate john("john@acme.com");
client.users().sync(john);
```

#### Create the file instance

Create the `2023_report` file instance in the `default` tenant:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/resource_instances \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "resource": "file",
    "key": "2023_report",
    "tenant": "default"
  }'
```

**Node.js**

```javascript
await permit.api.resourceInstances.create({
  resource: "file",
  key: "2023_report",
  tenant: "default",
});
```

**Go**

```go
report := models.ResourceInstanceCreate{
	Resource: "file",
	Key:      "2023_report",
	Tenant:   "default",
}
if _, err := client.ResourceInstances.Create(ctx, report); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceInstances.CreateAsync(
    new ResourceInstanceCreate { Key = "2023_report", Resource = "file", Tenant = "default" }
);
```

**Java**

```java
import io.permit.client.model.ResourceInstanceCreate;

permit.resourceInstances().create(
    ResourceInstanceCreate.builder("2023_report", "file", "default").build());
```

**Python**

```python
await permit.api.resource_instances.create(
    {
        "resource": "file",
        "key": "2023_report",
        "tenant": "default"
    }
)
```

**Ruby**

```ruby
permit.resource_instances.create(
  resource: 'file',
  key: '2023_report',
  tenant: 'default'
)
```

**PHP**

```php
use Permit\Model\ResourceInstanceCreate;

$permit->resourceInstances()->create(
    new ResourceInstanceCreate('2023_report', 'file', 'default'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_resource_instances:create(Permit, #{
    resource => ~"file",
    key => ~"2023_report",
    tenant => ~"default"
}).
```

**C++**

```cpp
const permit::ResourceInstanceCreate report("2023_report", "file", "default");
client.resource_instances().create(report);
```

> **Info: Tenant-boundaries for resource instances**
>
> Every resource instance belongs to a tenant. A tenant represents a separate end-customer account in your system, and keeping each instance in a tenant keeps end-customer data separated.

#### Assign John the viewer role on the file

A **role assignment** grants a user a role on a resource instance. Assign John the `viewer` role on `file:2023_report`:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/role_assignments \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "user": "john@acme.com",
    "role": "viewer",
    "resource_instance": "file:2023_report"
  }'
```

**Node.js**

```javascript
await permit.api.roleAssignments.assign({
  user: "john@acme.com",
  role: "viewer",
  resource_instance: "file:2023_report",
});
```

**Go**

```go
johnViewer := models.RoleAssignmentCreate{
	User:             "john@acme.com",
	Role:             "viewer",
	ResourceInstance: "file:2023_report",
}
if _, err := client.RoleAssignments.Assign(ctx, johnViewer); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RoleAssignments.AssignAsync(
    new RoleAssignmentCreate
    {
        User = "john@acme.com",
        Role = "viewer",
        ResourceInstance = "file:2023_report",
    }
);
```

**Java**

```java
import io.permit.client.model.RoleAssignmentCreate;

permit.roleAssignments().assign(
    RoleAssignmentCreate.builder("viewer", "john@acme.com")
        .resourceInstance("file:2023_report")
        .build());
```

**Python**

```python
await permit.api.role_assignments.assign(
    {
        "user": "john@acme.com",
        "role": "viewer",
        "resource_instance": "file:2023_report",
    }
)
```

**Ruby**

```ruby
permit.role_assignments.assign(
  user: 'john@acme.com',
  role: 'viewer',
  resource_instance: 'file:2023_report'
)
```

**PHP**

```php
use Permit\Model\RoleAssignmentCreate;

$permit->roleAssignments()->assign(new RoleAssignmentCreate(
    'viewer',
    'john@acme.com',
    resourceInstance: 'file:2023_report',
));
```

**Erlang**

```erlang
{ok, _} = permitio_role_assignments:assign(Permit, #{
    user => ~"john@acme.com",
    role => ~"viewer",
    resource_instance => ~"file:2023_report"
}).
```

**C++**

```cpp
permit::RoleAssignmentCreate john_viewer("viewer", "john@acme.com");
john_viewer.resource_instance = "file:2023_report";
client.role_assignments().assign(john_viewer);
```

#### Alternative: create the file instance implicitly

You can skip the call that creates the file instance. When you assign a role on an instance key that doesn't exist, Permit creates the resource instance. This request assigns John the `viewer` role and creates `file:2023_report`:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/role_assignments \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "user": "john@acme.com",
    "role": "viewer",
    "resource_instance": "file:2023_report",
    "tenant": "default"
  }'
```

**Node.js**

```javascript
await permit.api.roleAssignments.assign({
  user: "john@acme.com",
  role: "viewer",
  resource_instance: "file:2023_report",
  tenant: "default",
});
```

**Go**

```go
johnViewerInDefault := models.RoleAssignmentCreate{
	User:             "john@acme.com",
	Role:             "viewer",
	ResourceInstance: "file:2023_report",
	Tenant:           "default",
}
if _, err := client.RoleAssignments.Assign(ctx, johnViewerInDefault); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RoleAssignments.AssignAsync(
    new RoleAssignmentCreate
    {
        User = "john@acme.com",
        Role = "viewer",
        ResourceInstance = "file:2023_report",
        Tenant = "default",
    }
);
```

**Java**

```java
import io.permit.client.model.RoleAssignmentCreate;

permit.roleAssignments().assign(
    RoleAssignmentCreate.builder("viewer", "john@acme.com")
        .resourceInstance("file:2023_report")
        .tenant("default")
        .build());
```

**Python**

```python
await permit.api.role_assignments.assign(
    {
        "user": "john@acme.com",
        "role": "viewer",
        "resource_instance": "file:2023_report",
        "tenant": "default",
    }
)
```

**Ruby**

```ruby
permit.role_assignments.assign(
  user: 'john@acme.com',
  role: 'viewer',
  resource_instance: 'file:2023_report',
  tenant: 'default'
)
```

**PHP**

```php
use Permit\Model\RoleAssignmentCreate;

$permit->roleAssignments()->assign(new RoleAssignmentCreate(
    'viewer',
    'john@acme.com',
    resourceInstance: 'file:2023_report',
    tenant: 'default',
));
```

**Erlang**

```erlang
{ok, _} = permitio_role_assignments:assign(Permit, #{
    user => ~"john@acme.com",
    role => ~"viewer",
    resource_instance => ~"file:2023_report",
    tenant => ~"default"
}).
```

**C++**

```cpp
permit::RoleAssignmentCreate john_viewer_in_default("viewer", "john@acme.com");
john_viewer_in_default.resource_instance = "file:2023_report";
john_viewer_in_default.tenant = "default";
client.role_assignments().assign(john_viewer_in_default);
```

The `tenant` field is required when Permit creates the resource instance implicitly.

### 2. Folder-level access

Grant Jane the `editor` role on the `finance` folder. The steps match direct file access.

Create the user `jane@acme.com`:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/users \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "jane@acme.com"
  }'
```

**Node.js**

```javascript
await permit.api.users.sync({
  key: "jane@acme.com",
});
```

**Go**

```go
if _, err := client.Users.Sync(ctx, models.UserCreate{Key: "jane@acme.com"}); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.Users.SyncAsync(new UserCreate { Key = "jane@acme.com" });
```

**Java**

```java
import io.permit.client.model.UserCreate;

permit.users().sync(UserCreate.builder("jane@acme.com").build());
```

**Python**

```python
await permit.api.users.sync(
    {
        "key": "jane@acme.com",
    }
)
```

**Ruby**

```ruby
permit.users.sync(key: 'jane@acme.com')
```

**PHP**

```php
use Permit\Model\UserCreate;

$permit->users()->sync(new UserCreate('jane@acme.com'));
```

**Erlang**

```erlang
{ok, _} = permitio_users:sync(Permit, #{key => ~"jane@acme.com"}).
```

**C++**

```cpp
const permit::UserCreate jane("jane@acme.com");
client.users().sync(jane);
```

Create the `finance` folder instance:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/resource_instances \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "resource": "folder",
    "key": "finance",
    "tenant": "default"
  }'
```

**Node.js**

```javascript
await permit.api.resourceInstances.create({
  resource: "folder",
  key: "finance",
  tenant: "default",
});
```

**Go**

```go
finance := models.ResourceInstanceCreate{
	Resource: "folder",
	Key:      "finance",
	Tenant:   "default",
}
if _, err := client.ResourceInstances.Create(ctx, finance); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceInstances.CreateAsync(
    new ResourceInstanceCreate { Key = "finance", Resource = "folder", Tenant = "default" }
);
```

**Java**

```java
import io.permit.client.model.ResourceInstanceCreate;

permit.resourceInstances().create(
    ResourceInstanceCreate.builder("finance", "folder", "default").build());
```

**Python**

```python
await permit.api.resource_instances.create(
    {
        "resource": "folder",
        "key": "finance",
        "tenant": "default"
    }
)
```

**Ruby**

```ruby
permit.resource_instances.create(
  resource: 'folder',
  key: 'finance',
  tenant: 'default'
)
```

**PHP**

```php
use Permit\Model\ResourceInstanceCreate;

$permit->resourceInstances()->create(
    new ResourceInstanceCreate('finance', 'folder', 'default'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_resource_instances:create(Permit, #{
    resource => ~"folder",
    key => ~"finance",
    tenant => ~"default"
}).
```

**C++**

```cpp
const permit::ResourceInstanceCreate finance("finance", "folder", "default");
client.resource_instances().create(finance);
```

Assign Jane the `editor` role on `folder:finance`:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/role_assignments \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "user": "jane@acme.com",
    "role": "editor",
    "resource_instance": "folder:finance"
  }'
```

**Node.js**

```javascript
await permit.api.roleAssignments.assign({
  user: "jane@acme.com",
  role: "editor",
  resource_instance: "folder:finance",
});
```

**Go**

```go
janeEditor := models.RoleAssignmentCreate{
	User:             "jane@acme.com",
	Role:             "editor",
	ResourceInstance: "folder:finance",
}
if _, err := client.RoleAssignments.Assign(ctx, janeEditor); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RoleAssignments.AssignAsync(
    new RoleAssignmentCreate
    {
        User = "jane@acme.com",
        Role = "editor",
        ResourceInstance = "folder:finance",
    }
);
```

**Java**

```java
import io.permit.client.model.RoleAssignmentCreate;

permit.roleAssignments().assign(
    RoleAssignmentCreate.builder("editor", "jane@acme.com")
        .resourceInstance("folder:finance")
        .build());
```

**Python**

```python
await permit.api.role_assignments.assign(
    {
        "user": "jane@acme.com",
        "role": "editor",
        "resource_instance": "folder:finance",
    }
)
```

**Ruby**

```ruby
permit.role_assignments.assign(
  user: 'jane@acme.com',
  role: 'editor',
  resource_instance: 'folder:finance'
)
```

**PHP**

```php
use Permit\Model\RoleAssignmentCreate;

$permit->roleAssignments()->assign(new RoleAssignmentCreate(
    'editor',
    'jane@acme.com',
    resourceInstance: 'folder:finance',
));
```

**Erlang**

```erlang
{ok, _} = permitio_role_assignments:assign(Permit, #{
    user => ~"jane@acme.com",
    role => ~"editor",
    resource_instance => ~"folder:finance"
}).
```

**C++**

```cpp
permit::RoleAssignmentCreate jane_editor("editor", "jane@acme.com");
jane_editor.resource_instance = "folder:finance";
client.role_assignments().assign(jane_editor);
```

### 3. Propagate folder permissions to files

Jane can `list-files`, `create-file`, and `rename` on the `finance` folder. She has no access to files in the folder yet, because no file is linked to the folder and no rule passes folder roles down to files.

#### Link the file to the folder

Create a `parent` relationship tuple with `folder:finance` as the subject and `file:2023_report` as the object:

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/relationship_tuples \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "subject": "folder:finance",
    "relation": "parent",
    "object": "file:2023_report"
  }'
```

**Node.js**

```javascript
await permit.api.relationshipTuples.create({
  subject: "folder:finance",
  relation: "parent",
  object: "file:2023_report",
});
```

**Go**

```go
inFinance := models.RelationshipTupleCreate{
	Subject:  "folder:finance",
	Relation: "parent",
	Object:   "file:2023_report",
}
if _, err := client.RelationshipTuples.Create(ctx, inFinance); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RelationshipTuples.CreateAsync(
    new RelationshipTupleCreate
    {
        Subject = "folder:finance",
        Relation = "parent",
        ObjectKey = "file:2023_report",
    }
);
```

**Java**

```java
import io.permit.client.model.RelationshipTupleCreate;

permit.relationshipTuples().create(
    RelationshipTupleCreate.builder("folder:finance", "parent", "file:2023_report").build());
```

**Python**

```python
await permit.api.relationship_tuples.create(
    {
        "subject": "folder:finance",
        "relation": "parent",
        "object": "file:2023_report",
    }
)
```

**Ruby**

```ruby
permit.relationship_tuples.create(
  subject: 'folder:finance',
  relation: 'parent',
  object_key: 'file:2023_report'
)
```

**PHP**

```php
use Permit\Model\RelationshipTupleCreate;

$permit->relationshipTuples()->create(
    new RelationshipTupleCreate('folder:finance', 'parent', 'file:2023_report'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_relationship_tuples:create(Permit, #{
    subject => ~"folder:finance",
    relation => ~"parent",
    object_key => ~"file:2023_report"
}).
```

**C++**

```cpp
const permit::RelationshipTupleCreate in_finance("folder:finance", "parent", "file:2023_report");
client.relationship_tuples().create(in_finance);
```

> **Info: Relationship tuples vs. Role assignments**
>
> - A role assignment creates a role relationship between a user and a resource instance.
> - A relationship tuple creates a relationship between two resource instances.
>
> A role assignment is a relationship tuple where the subject is a user and the relation is a role.

#### Derive file roles from folder roles

A **role derivation** is a schema rule: a role on one resource instance grants another role on a **related** resource instance.

The rule in general form:

```text
If a user has role `A` on a folder `X`, it implies that the same user
should be automatically granted a role `B` on all files where
the file `parent` is the `X` folder.
```

In this model, a user with the `editor` role on a folder gets the `editor` role on every file whose `parent` is that folder. The request updates the `file#editor` role:

#### folder#editor -> file#editor (via `parent`)

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/roles/editor \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "editor"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("file", "editor", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "editor",
      },
    ],
  },
});
```

**Go**

```go
editors := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "editor", OnResource: "folder", LinkedByRelation: "parent"},
	},
}
editorsUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(editors)}
if _, err := client.ResourceRoles.Update(ctx, "file", "editor", editorsUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "file",
    "editor",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "editor",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit editors = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("editor", "folder", "parent").build()))
    .build();
permit.resourceRoles().update(
    "file", "editor", ResourceRoleUpdate.builder().grantedTo(editors).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "file",
    "editor",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "editor",
                },
            ],
        },
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'file',
  'editor',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'editor' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('file', 'editor', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('editor', 'folder', 'parent'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"file", ~"editor", #{
    granted_to => #{users_with_role => [
        #{role => ~"editor", on_resource => ~"folder", linked_by_relation => ~"parent"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit editors;
editors.users_with_role = {permit::DerivedRoleRuleCreate("editor", "folder", "parent")};

permit::ResourceRoleUpdate editors_update;
editors_update.granted_to = editors;
client.resource_roles().update("file", "editor", editors_update);
```

The URL names the granted role (`file#editor`). The `granted_to` body grants the role to users with `folder#editor` on a folder linked by `parent`.

Add the same derivation for the `commenter` and `viewer` roles.

#### folder#commenter -> file#commenter (via `parent`)

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/roles/commenter \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "commenter"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("file", "commenter", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "commenter",
      },
    ],
  },
});
```

**Go**

```go
commenters := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "commenter", OnResource: "folder", LinkedByRelation: "parent"},
	},
}
commentersUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(commenters)}
if _, err := client.ResourceRoles.Update(ctx, "file", "commenter", commentersUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "file",
    "commenter",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "commenter",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit commenters = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("commenter", "folder", "parent").build()))
    .build();
permit.resourceRoles().update(
    "file", "commenter", ResourceRoleUpdate.builder().grantedTo(commenters).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "file",
    "commenter",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "commenter",
                }
            ]
        }
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'file',
  'commenter',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'commenter' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('file', 'commenter', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('commenter', 'folder', 'parent'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"file", ~"commenter", #{
    granted_to => #{users_with_role => [
        #{role => ~"commenter", on_resource => ~"folder", linked_by_relation => ~"parent"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit commenters;
commenters.users_with_role = {permit::DerivedRoleRuleCreate("commenter", "folder", "parent")};

permit::ResourceRoleUpdate commenters_update;
commenters_update.granted_to = commenters;
client.resource_roles().update("file", "commenter", commenters_update);
```

#### folder#viewer -> file#viewer (via `parent`)

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/roles/viewer \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "viewer"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("file", "viewer", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "viewer",
      },
    ],
  },
});
```

**Go**

```go
viewers := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "viewer", OnResource: "folder", LinkedByRelation: "parent"},
	},
}
viewersUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(viewers)}
if _, err := client.ResourceRoles.Update(ctx, "file", "viewer", viewersUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "file",
    "viewer",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "viewer",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit viewers = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("viewer", "folder", "parent").build()))
    .build();
permit.resourceRoles().update(
    "file", "viewer", ResourceRoleUpdate.builder().grantedTo(viewers).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "file",
    "viewer",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "viewer",
                }
            ]
        }
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'file',
  'viewer',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'viewer' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('file', 'viewer', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('viewer', 'folder', 'parent'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"file", ~"viewer", #{
    granted_to => #{users_with_role => [
        #{role => ~"viewer", on_resource => ~"folder", linked_by_relation => ~"parent"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit viewers;
viewers.users_with_role = {permit::DerivedRoleRuleCreate("viewer", "folder", "parent")};

permit::ResourceRoleUpdate viewers_update;
viewers_update.granted_to = viewers;
client.resource_roles().update("file", "viewer", viewers_update);
```

The `folder#commenter` and `folder#viewer` roles now differ, because each one grants a different role on files.

### 4. Account admin permissions

A user with the `admin` role on an account gets the `editor` role on every folder and file in the account. To implement this rule, create the `acme` account instance, link the folder and the file to it, and add role derivations.

#### Create the account:acme instance

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/resource_instances \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "resource": "account",
    "key": "acme",
    "tenant": "default"
  }'
```

**Node.js**

```javascript
await permit.api.resourceInstances.create({
  resource: "account",
  key: "acme",
  tenant: "default",
});
```

**Go**

```go
acme := models.ResourceInstanceCreate{
	Resource: "account",
	Key:      "acme",
	Tenant:   "default",
}
if _, err := client.ResourceInstances.Create(ctx, acme); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceInstances.CreateAsync(
    new ResourceInstanceCreate { Key = "acme", Resource = "account", Tenant = "default" }
);
```

**Java**

```java
import io.permit.client.model.ResourceInstanceCreate;

permit.resourceInstances().create(
    ResourceInstanceCreate.builder("acme", "account", "default").build());
```

**Python**

```python
await permit.api.resource_instances.create(
    {
        "resource": "account",
        "key": "acme",
        "tenant": "default",
    }
)
```

**Ruby**

```ruby
permit.resource_instances.create(
  resource: 'account',
  key: 'acme',
  tenant: 'default'
)
```

**PHP**

```php
use Permit\Model\ResourceInstanceCreate;

$permit->resourceInstances()->create(
    new ResourceInstanceCreate('acme', 'account', 'default'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_resource_instances:create(Permit, #{
    resource => ~"account",
    key => ~"acme",
    tenant => ~"default"
}).
```

**C++**

```cpp
const permit::ResourceInstanceCreate acme("acme", "account", "default");
client.resource_instances().create(acme);
```

#### Link folder:finance to account:acme

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/relationship_tuples \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "subject": "account:acme",
    "relation": "account",
    "object": "folder:finance"
  }'
```

**Node.js**

```javascript
await permit.api.relationshipTuples.create({
  subject: "account:acme",
  relation: "account",
  object: "folder:finance",
});
```

**Go**

```go
acmeFinance := models.RelationshipTupleCreate{
	Subject:  "account:acme",
	Relation: "account",
	Object:   "folder:finance",
}
if _, err := client.RelationshipTuples.Create(ctx, acmeFinance); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RelationshipTuples.CreateAsync(
    new RelationshipTupleCreate
    {
        Subject = "account:acme",
        Relation = "account",
        ObjectKey = "folder:finance",
    }
);
```

**Java**

```java
import io.permit.client.model.RelationshipTupleCreate;

permit.relationshipTuples().create(
    RelationshipTupleCreate.builder("account:acme", "account", "folder:finance").build());
```

**Python**

```python
await permit.api.relationship_tuples.create(
    {
        "subject": "account:acme",
        "relation": "account",
        "object": "folder:finance",
    }
)
```

**Ruby**

```ruby
permit.relationship_tuples.create(
  subject: 'account:acme',
  relation: 'account',
  object_key: 'folder:finance'
)
```

**PHP**

```php
use Permit\Model\RelationshipTupleCreate;

$permit->relationshipTuples()->create(
    new RelationshipTupleCreate('account:acme', 'account', 'folder:finance'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_relationship_tuples:create(Permit, #{
    subject => ~"account:acme",
    relation => ~"account",
    object_key => ~"folder:finance"
}).
```

**C++**

```cpp
const permit::RelationshipTupleCreate acme_finance("account:acme", "account", "folder:finance");
client.relationship_tuples().create(acme_finance);
```

#### Link file:2023_report to account:acme

**cURL**

```bash
curl https://api.permit.io/v2/facts/$permit_project/$permit_env/relationship_tuples \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "subject": "account:acme",
    "relation": "account",
    "object": "file:2023_report"
  }'
```

**Node.js**

```javascript
await permit.api.relationshipTuples.create({
  subject: "account:acme",
  relation: "account",
  object: "file:2023_report",
});
```

**Go**

```go
acmeReport := models.RelationshipTupleCreate{
	Subject:  "account:acme",
	Relation: "account",
	Object:   "file:2023_report",
}
if _, err := client.RelationshipTuples.Create(ctx, acmeReport); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.RelationshipTuples.CreateAsync(
    new RelationshipTupleCreate
    {
        Subject = "account:acme",
        Relation = "account",
        ObjectKey = "file:2023_report",
    }
);
```

**Java**

```java
import io.permit.client.model.RelationshipTupleCreate;

permit.relationshipTuples().create(
    RelationshipTupleCreate.builder("account:acme", "account", "file:2023_report").build());
```

**Python**

```python
await permit.api.relationship_tuples.create(
    {
        "subject": "account:acme",
        "relation": "account",
        "object": "file:2023_report",
    }
)
```

**Ruby**

```ruby
permit.relationship_tuples.create(
  subject: 'account:acme',
  relation: 'account',
  object_key: 'file:2023_report'
)
```

**PHP**

```php
use Permit\Model\RelationshipTupleCreate;

$permit->relationshipTuples()->create(
    new RelationshipTupleCreate('account:acme', 'account', 'file:2023_report'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_relationship_tuples:create(Permit, #{
    subject => ~"account:acme",
    relation => ~"account",
    object_key => ~"file:2023_report"
}).
```

**C++**

```cpp
const permit::RelationshipTupleCreate acme_report("account:acme", "account", "file:2023_report");
client.relationship_tuples().create(acme_report);
```

#### Derive editor roles from account admin

Role derivations chain. When `account#admin` grants `folder#editor`, the `folder#editor` role then grants `file#editor` on files in that folder.

Grant `folder#editor` to users with `account#admin` on the folder's account. The request also grants `folder#editor` to users with `folder#editor` on a `parent` folder, so editor access flows into nested folders:

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/folder/roles/editor \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "account",
                "on_resource": "account",
                "role": "admin"
            },
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "editor"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("folder", "editor", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "account",
        on_resource: "account",
        role: "admin",
      },
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "editor",
      },
    ],
  },
});
```

**Go**

```go
admins := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "admin", OnResource: "account", LinkedByRelation: "account"},
		{Role: "editor", OnResource: "folder", LinkedByRelation: "parent"},
	},
}
adminsUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(admins)}
if _, err := client.ResourceRoles.Update(ctx, "folder", "editor", adminsUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "folder",
    "editor",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "admin",
                    OnResource = "account",
                    LinkedByRelation = "account",
                },
                new DerivedRoleRuleCreate
                {
                    Role = "editor",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit admins = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("admin", "account", "account").build(),
        DerivedRoleRuleCreate.builder("editor", "folder", "parent").build()))
    .build();
permit.resourceRoles().update(
    "folder", "editor", ResourceRoleUpdate.builder().grantedTo(admins).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "folder",
    "editor",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "account",
                    "on_resource": "account",
                    "role": "admin",
                },
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "editor",
                },
            ]
        }
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'folder',
  'editor',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'account', on_resource: 'account', role: 'admin' },
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'editor' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('folder', 'editor', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('admin', 'account', 'account'),
        new DerivedRoleRuleCreate('editor', 'folder', 'parent'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"folder", ~"editor", #{
    granted_to => #{users_with_role => [
        #{role => ~"admin", on_resource => ~"account", linked_by_relation => ~"account"},
        #{role => ~"editor", on_resource => ~"folder", linked_by_relation => ~"parent"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit admins;
admins.users_with_role = {
    permit::DerivedRoleRuleCreate("admin", "account", "account"),
    permit::DerivedRoleRuleCreate("editor", "folder", "parent"),
};

permit::ResourceRoleUpdate admins_update;
admins_update.granted_to = admins;
client.resource_roles().update("folder", "editor", admins_update);
```

Grant `file#editor` to users with `account#admin` on the file's account. A `PATCH` request replaces the `granted_to` list, so the request repeats the existing `folder#editor` derivation:

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/roles/editor \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "account",
                "on_resource": "account",
                "role": "admin"
            },
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "editor"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("file", "editor", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "account",
        on_resource: "account",
        role: "admin",
      },
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "editor",
      },
    ],
  },
});
```

**Go**

```go
fileEditors := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "admin", OnResource: "account", LinkedByRelation: "account"},
		{Role: "editor", OnResource: "folder", LinkedByRelation: "parent"},
	},
}
fileEditorsUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(fileEditors)}
if _, err := client.ResourceRoles.Update(ctx, "file", "editor", fileEditorsUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "file",
    "editor",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "admin",
                    OnResource = "account",
                    LinkedByRelation = "account",
                },
                new DerivedRoleRuleCreate
                {
                    Role = "editor",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit fileEditors = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("admin", "account", "account").build(),
        DerivedRoleRuleCreate.builder("editor", "folder", "parent").build()))
    .build();
permit.resourceRoles().update(
    "file", "editor", ResourceRoleUpdate.builder().grantedTo(fileEditors).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "file",
    "editor",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "account",
                    "on_resource": "account",
                    "role": "admin",
                },
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "editor",
                },
            ]
        }
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'file',
  'editor',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'account', on_resource: 'account', role: 'admin' },
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'editor' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('file', 'editor', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('admin', 'account', 'account'),
        new DerivedRoleRuleCreate('editor', 'folder', 'parent'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"file", ~"editor", #{
    granted_to => #{users_with_role => [
        #{role => ~"admin", on_resource => ~"account", linked_by_relation => ~"account"},
        #{role => ~"editor", on_resource => ~"folder", linked_by_relation => ~"parent"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit file_editors;
file_editors.users_with_role = {
    permit::DerivedRoleRuleCreate("admin", "account", "account"),
    permit::DerivedRoleRuleCreate("editor", "folder", "parent"),
};

permit::ResourceRoleUpdate file_editors_update;
file_editors_update.granted_to = file_editors;
client.resource_roles().update("file", "editor", file_editors_update);
```

### 5. Share a file with everyone in the account

To give every member of an account the `editor` role on a specific file, add a relation from files to accounts called `account_global`. Then add a role derivation that grants `file#editor` to users with `account#member` on an account linked by `account_global`. To share a file, create an `account_global` relationship tuple with the account as the subject and the file as the object.

Create the `account_global` relation:

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/relations \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "key": "account_global",
    "name": "Account Global",
    "subject_resource": "account"
  }'
```

**Node.js**

```javascript
await permit.api.resourceRelations.create("file", {
  key: "account_global",
  name: "Account Global",
  subject_resource: "account",
});
```

**Go**

```go
accountGlobal := models.RelationCreate{
	Key:             "account_global",
	Name:            "Account Global",
	SubjectResource: "account",
}
if _, err := client.ResourceRelations.Create(ctx, "file", accountGlobal); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRelations.CreateAsync(
    "file",
    new RelationCreate
    {
        Key = "account_global",
        Name = "Account Global",
        SubjectResource = "account",
    }
);
```

**Java**

```java
import io.permit.client.model.RelationCreate;

permit.resourceRelations().create(
    "file", RelationCreate.builder("account_global", "Account Global", "account").build());
```

**Python**

```python
await permit.api.resource_relations.create(
    "file",
    {
        "key": "account_global",
        "name": "Account Global",
        "subject_resource": "account",
    }
)
```

**Ruby**

```ruby
permit.resource_relations.create(
  'file',
  key: 'account_global',
  name: 'Account Global',
  subject_resource: 'account'
)
```

**PHP**

```php
use Permit\Model\RelationCreate;

$permit->resourceRelations()->create(
    'file',
    new RelationCreate('account_global', 'Account Global', 'account'),
);
```

**Erlang**

```erlang
{ok, _} = permitio_resource_relations:create(Permit, ~"file", #{
    key => ~"account_global",
    name => ~"Account Global",
    subject_resource => ~"account"
}).
```

**C++**

```cpp
const permit::RelationCreate account_global("account_global", "Account Global", "account");
client.resource_relations().create("file", account_global);
```

Add the derivation to `file#editor`. A `PATCH` request replaces the `granted_to` list, so include every existing derivation for the role:

**cURL**

```bash
curl https://api.permit.io/v2/schema/$permit_project/$permit_env/resources/file/roles/editor \
  -X PATCH \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "granted_to": {
        "users_with_role": [
            {
                "linked_by_relation": "account_global",
                "on_resource": "account",
                "role": "member"
            },
            {
                "linked_by_relation": "account",
                "on_resource": "account",
                "role": "admin"
            },
            {
                "linked_by_relation": "parent",
                "on_resource": "folder",
                "role": "editor"
            }
        ]
	}
  }'
```

**Node.js**

```javascript
await permit.api.resourceRoles.update("file", "editor", {
  granted_to: {
    users_with_role: [
      {
        linked_by_relation: "parent",
        on_resource: "folder",
        role: "editor",
      },
      {
        linked_by_relation: "account",
        on_resource: "account",
        role: "admin",
      },
      {
        linked_by_relation: "account_global",
        on_resource: "account",
        role: "member",
      },
    ],
  },
});
```

**Go**

```go
allMembers := models.DerivedRoleBlockEdit{
	UsersWithRole: []models.DerivedRoleRuleCreate{
		{Role: "editor", OnResource: "folder", LinkedByRelation: "parent"},
		{Role: "admin", OnResource: "account", LinkedByRelation: "account"},
		{Role: "member", OnResource: "account", LinkedByRelation: "account_global"},
	},
}
allMembersUpdate := models.ResourceRoleUpdate{GrantedTo: models.Some(allMembers)}
if _, err := client.ResourceRoles.Update(ctx, "file", "editor", allMembersUpdate); err != nil {
	log.Fatal(err)
}
```

**.NET**

```csharp
using PermitSDK.Api;

await permit.ResourceRoles.UpdateAsync(
    "file",
    "editor",
    new ResourceRoleUpdate
    {
        GrantedTo = new DerivedRoleBlockEdit
        {
            UsersWithRole =
            [
                new DerivedRoleRuleCreate
                {
                    Role = "editor",
                    OnResource = "folder",
                    LinkedByRelation = "parent",
                },
                new DerivedRoleRuleCreate
                {
                    Role = "admin",
                    OnResource = "account",
                    LinkedByRelation = "account",
                },
                new DerivedRoleRuleCreate
                {
                    Role = "member",
                    OnResource = "account",
                    LinkedByRelation = "account_global",
                },
            ],
        },
    }
);
```

**Java**

```java
import io.permit.client.model.DerivedRoleBlockEdit;
import io.permit.client.model.DerivedRoleRuleCreate;
import io.permit.client.model.ResourceRoleUpdate;
import java.util.List;

DerivedRoleBlockEdit allMembers = DerivedRoleBlockEdit.builder()
    .usersWithRole(List.of(
        DerivedRoleRuleCreate.builder("editor", "folder", "parent").build(),
        DerivedRoleRuleCreate.builder("admin", "account", "account").build(),
        DerivedRoleRuleCreate.builder("member", "account", "account_global").build()))
    .build();
permit.resourceRoles().update(
    "file", "editor", ResourceRoleUpdate.builder().grantedTo(allMembers).build());
```

**Python**

```python
await permit.api.resource_roles.update(
    "file",
    "editor",
    {
        "granted_to": {
            "users_with_role": [
                {
                    "linked_by_relation": "parent",
                    "on_resource": "folder",
                    "role": "editor",
                },
                {
                    "linked_by_relation": "account",
                    "on_resource": "account",
                    "role": "admin",
                },
                {
                    "linked_by_relation": "account_global",
                    "on_resource": "account",
                    "role": "member",
                },
            ]
        }
    }
)
```

**Ruby**

```ruby
permit.resource_roles.update(
  'file',
  'editor',
  granted_to: {
    users_with_role: [
      { linked_by_relation: 'parent', on_resource: 'folder', role: 'editor' },
      { linked_by_relation: 'account', on_resource: 'account', role: 'admin' },
      { linked_by_relation: 'account_global', on_resource: 'account', role: 'member' }
    ]
  }
)
```

**PHP**

```php
use Permit\Model\DerivedRoleBlockEdit;
use Permit\Model\DerivedRoleRuleCreate;
use Permit\Model\ResourceRoleUpdate;

$permit->resourceRoles()->update('file', 'editor', new ResourceRoleUpdate(
    grantedTo: new DerivedRoleBlockEdit(usersWithRole: [
        new DerivedRoleRuleCreate('editor', 'folder', 'parent'),
        new DerivedRoleRuleCreate('admin', 'account', 'account'),
        new DerivedRoleRuleCreate('member', 'account', 'account_global'),
    ]),
));
```

**Erlang**

```erlang
{ok, _} = permitio_resource_roles:update(Permit, ~"file", ~"editor", #{
    granted_to => #{users_with_role => [
        #{role => ~"editor", on_resource => ~"folder", linked_by_relation => ~"parent"},
        #{role => ~"admin", on_resource => ~"account", linked_by_relation => ~"account"},
        #{role => ~"member", on_resource => ~"account", linked_by_relation => ~"account_global"}
    ]}
}).
```

**C++**

```cpp
permit::DerivedRoleBlockEdit all_members;
all_members.users_with_role = {
    permit::DerivedRoleRuleCreate("editor", "folder", "parent"),
    permit::DerivedRoleRuleCreate("admin", "account", "account"),
    permit::DerivedRoleRuleCreate("member", "account", "account_global"),
};

permit::ResourceRoleUpdate all_members_update;
all_members_update.granted_to = all_members;
client.resource_roles().update("file", "editor", all_members_update);
```

## Check permissions

Check what John and Jane can do on `file:2023_report`.

### Run a PDP container

The PDP is a container that fetches the policy and data from the Permit control plane and answers permission checks locally. Run it with your environment API key. For other ways to run a PDP, see [Run the PDP](/overview/run-pdp/).

The PDP connects to `https://api.permit.io` by default. See [PDP configuration](/concepts/pdp/configuration/).

```bash
docker run -it \
    -e PDP_API_KEY=<YOUR_API_KEY> \
    -p 7766:7000 \
    permitio/pdp-v2:latest
```

The `-p 7766:7000` mapping serves permission checks at `http://localhost:7766`.

The SDK checks below don't pass a tenant, so the SDK uses the `default` tenant. The clients that you created in Set up your client send the checks to the PDP at `http://localhost:7766`. In .NET, this address is the default.

In Node.js and Python, `await` the check. Without `await`, the result is a promise or a coroutine instead of the decision, and both are always truthy.

### Check John's access

Check whether John can read the file:

**cURL**

```bash
curl http://localhost:7766/allowed \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
        "user": {
            "key": "john@acme.com"
        },
        "resource": {
            "tenant": "default",
            "type": "file",
            "key": "2023_report"
        },
        "action": "read"
  }'
```

**Node.js**

```js
const johnCanRead = await permit.check(
  // user
  "john@acme.com",
  // action
  "read",
  // resource
  {
    type: "file",
    key: "2023_report",
  }
);
console.log(johnCanRead);
```

**Go**

```go
johnCanRead, err := client.Check(ctx,
	permit.User{Key: "john@acme.com"},
	"read",
	permit.Resource{Type: "file", Key: "2023_report"},
)
if err != nil {
	log.Fatal(err)
}
fmt.Println(johnCanRead)
```

**.NET**

```csharp
using PermitSDK;

bool johnCanRead = await permit.CheckAsync(
    "john@acme.com",
    "read",
    new Resource("file") { Key = "2023_report" }
);
Console.WriteLine(johnCanRead);
```

**Java**

```java
import io.permit.client.Resource;
import io.permit.client.User;

boolean johnCanRead = permit.check(
    User.of("john@acme.com"), "read", Resource.of("file", "2023_report"));
System.out.println(johnCanRead);
```

**Python**

```python
allowed = await permit.check(
    # user
    "john@acme.com",
    # action
    "read",
    # resource
    {
        "type": "file",
        "key": "2023_report",
    },
)
print(allowed)
```

**Ruby**

```ruby
allowed = permit.check('john@acme.com', 'read', { type: 'file', key: '2023_report' })
puts allowed
```

**PHP**

```php
use Permit\CheckResource;

$file = new CheckResource('file', '2023_report');
$allowed = $permit->check('john@acme.com', 'read', $file);
echo $allowed ? 'true' : 'false', "\n";
```

**Erlang**

```erlang
{ok, JohnCanRead} = permitio:check(
    Permit, ~"john@acme.com", ~"read", #{type => ~"file", key => ~"2023_report"}
).
io:format("~p~n", [JohnCanRead]).
```

**C++**

```cpp
const bool john_can_read =
    client.check("john@acme.com", "read", permit::Resource("file", "2023_report"));
std::cout << std::boolalpha << john_can_read << '\n';
```

The check returns `true` (the cURL response contains `"allow": true`). John can read the file through his direct `file#viewer` role.

Check whether John can update the file:

**cURL**

```bash
curl http://localhost:7766/allowed \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
        "user": {
            "key": "john@acme.com"
        },
        "resource": {
            "tenant": "default",
            "type": "file",
            "key": "2023_report"
        },
        "action": "update"
  }'
```

**Node.js**

```js
const johnCanUpdate = await permit.check(
  // user
  "john@acme.com",
  // action
  "update",
  // resource
  {
    type: "file",
    key: "2023_report",
  }
);
console.log(johnCanUpdate);
```

**Go**

```go
johnCanUpdate, err := client.Check(ctx,
	permit.User{Key: "john@acme.com"},
	"update",
	permit.Resource{Type: "file", Key: "2023_report"},
)
if err != nil {
	log.Fatal(err)
}
fmt.Println(johnCanUpdate)
```

**.NET**

```csharp
using PermitSDK;

bool johnCanUpdate = await permit.CheckAsync(
    "john@acme.com",
    "update",
    new Resource("file") { Key = "2023_report" }
);
Console.WriteLine(johnCanUpdate);
```

**Java**

```java
import io.permit.client.Resource;
import io.permit.client.User;

boolean johnCanUpdate = permit.check(
    User.of("john@acme.com"), "update", Resource.of("file", "2023_report"));
System.out.println(johnCanUpdate);
```

**Python**

```python
allowed = await permit.check(
    # user
    "john@acme.com",
    # action
    "update",
    # resource
    {
        "type": "file",
        "key": "2023_report",
    },
)
print(allowed)
```

**Ruby**

```ruby
allowed = permit.check('john@acme.com', 'update', { type: 'file', key: '2023_report' })
puts allowed
```

**PHP**

```php
use Permit\CheckResource;

$file = new CheckResource('file', '2023_report');
$allowed = $permit->check('john@acme.com', 'update', $file);
echo $allowed ? 'true' : 'false', "\n";
```

**Erlang**

```erlang
{ok, JohnCanUpdate} = permitio:check(
    Permit, ~"john@acme.com", ~"update", #{type => ~"file", key => ~"2023_report"}
).
io:format("~p~n", [JohnCanUpdate]).
```

**C++**

```cpp
const bool john_can_update =
    client.check("john@acme.com", "update", permit::Resource("file", "2023_report"));
std::cout << std::boolalpha << john_can_update << '\n';
```

The check returns `false`, because the `viewer` role doesn't include `update`.

### Check Jane's access

Check whether Jane can update the file:

**cURL**

```bash
curl http://localhost:7766/allowed \
  -X POST \
  -H "Authorization: Bearer $permit_sdk_api_key" \
  -H "Content-Type: application/json" \
  -d '{
        "user": {
            "key": "jane@acme.com"
        },
        "resource": {
            "tenant": "default",
            "type": "file",
            "key": "2023_report"
        },
        "action": "update"
  }'
```

**Node.js**

```js
const janeCanUpdate = await permit.check(
  // user
  "jane@acme.com",
  // action
  "update",
  // resource
  {
    type: "file",
    key: "2023_report",
  }
);
console.log(janeCanUpdate);
```

**Go**

```go
janeCanUpdate, err := client.Check(ctx,
	permit.User{Key: "jane@acme.com"},
	"update",
	permit.Resource{Type: "file", Key: "2023_report"},
)
if err != nil {
	log.Fatal(err)
}
fmt.Println(janeCanUpdate)
```

**.NET**

```csharp
using PermitSDK;

bool janeCanUpdate = await permit.CheckAsync(
    "jane@acme.com",
    "update",
    new Resource("file") { Key = "2023_report" }
);
Console.WriteLine(janeCanUpdate);
```

**Java**

```java
import io.permit.client.Resource;
import io.permit.client.User;

boolean janeCanUpdate = permit.check(
    User.of("jane@acme.com"), "update", Resource.of("file", "2023_report"));
System.out.println(janeCanUpdate);
```

**Python**

```python
allowed = await permit.check(
    # user
    "jane@acme.com",
    # action
    "update",
    # resource
    {
        "type": "file",
        "key": "2023_report",
    },
)
print(allowed)
```

**Ruby**

```ruby
allowed = permit.check('jane@acme.com', 'update', { type: 'file', key: '2023_report' })
puts allowed
```

**PHP**

```php
use Permit\CheckResource;

$file = new CheckResource('file', '2023_report');
$allowed = $permit->check('jane@acme.com', 'update', $file);
echo $allowed ? 'true' : 'false', "\n";
```

**Erlang**

```erlang
{ok, JaneCanUpdate} = permitio:check(
    Permit, ~"jane@acme.com", ~"update", #{type => ~"file", key => ~"2023_report"}
).
io:format("~p~n", [JaneCanUpdate]).
```

**C++**

```cpp
const bool jane_can_update =
    client.check("jane@acme.com", "update", permit::Resource("file", "2023_report"));
std::cout << std::boolalpha << jane_can_update << '\n';
```

The check returns `true`. Jane has `folder#editor` on `folder:finance`, and the role derivation grants her `file#editor` on `file:2023_report` through the `parent` relationship.

## Next steps

- Learn the ReBAC terms in [What is ReBAC?](/how-to/build-policies/rebac/overview/).
- Build ReBAC policies in the Permit dashboard with [Build ReBAC policies](/how-to/build-policies/rebac/building-rebac-policies/).
- See a banking model that combines RBAC, ABAC, and ReBAC in [Banking app example: Mesa Verde](/modeling/mesa-verde/).
- Run a PDP for your application with [Run the PDP](/overview/run-pdp/).
