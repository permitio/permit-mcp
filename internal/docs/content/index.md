path: /
title: Permit.io Docs

# Permit.io Docs

## Permit.io Documentation

Add fine-grained authorization to your apps, APIs, and AI agents. Model policy in the UI or as code, enforce it with an SDK call, and run decisions next to your services.

[Quickstart](/quickstart/) [API reference](https://api.permit.io/v2/redoc)

Node.js permit.check()

```
// Ask the PDP next to your service
const permitted = await permit.check(
  "john@permit.io", // user
  "read",           // action
  "document"        // resource
);
```

Every SDK exposes the same check. [How checks work](/how-to/enforce-permissions/check/)

## Choose your path

- [Authorize your app and API Model roles, attributes, and relationships, then call permit.check() from your backend.](/quickstart/)
- [Secure AI agents with MCP Gateway Put the gateway in front of MCP servers so every tool call is checked against policy and logged.](/permit-mcp-gateway/)
- [Embed access requests and user management Add Permit Elements to your app so users can request access and admins can manage their own teams.](/embeddable-uis/overview/)
- [Deploy the PDP Use the managed Cloud PDP, run a container PDP next to your services, or run Nexus PDP for large data sets in your network.](/concepts/pdp/overview/)

## Go beyond a yes or no

One check answers one question. These calls answer many at once, or ask the question the other way around.

[Filter data by permission](/how-to/enforce-permissions/data-filtering/)

- [Bulk check `bulkCheck()` Evaluate many user, action, and resource checks in a single call, for lists, tables, and dashboards.](/how-to/enforce-permissions/bulk-check/)
- [Get user permissions `getUserPermissions()` Return everything a user can do across resources and tenants, including ABAC access, to drive your UI.](/how-to/enforce-permissions/user-permissions/)
- [Get authorized users `authorized_users()` List the users who can perform an action on a resource, with the role assignments that grant it.](/how-to/enforce-permissions/authorized-users/)
- [Check in all tenants `checkInAllTenants()` Find every tenant where a user can perform an action, without one check per tenant.](/how-to/enforce-permissions/all-tenants-check/)

## How it works

[Read how Permit works](/overview/how-does-it-work/)

How a permission decision is made

1. [Identity](/authentication/permit-and-authentication/) A user, service, or AI agent, authenticated by your identity provider.
2. [Request](/how-to/enforce-permissions/check/) Your code asks: can this identity perform this action on this resource?
3. [Policy decision point](/concepts/pdp/overview/) Runs in your VPC next to your services and evaluates policy with OPA or Cedar.
4. [Decision](/how-to/use-audit-logs/debug-mode/) Allow or deny, returned to your code. The decision log records why.
5. [Audit](/how-to/use-audit-logs/types-and-filtering/) Every decision is logged and can be forwarded to your logging stack or SIEM.

Example decision log entry allow

user

john@permit.io

action

read

resource

document:q3-report (tenant: default)

reason

john@permit.io has the viewer role in tenant default, and viewer can read document

decided by

PDP in your VPC

The same five steps apply whether the caller is a person clicking a button or an agent calling a tool. Only the identity changes.

## SDKs and tools

Each tile opens the quickstart for that SDK or tool.

[All SDKs](/sdk/sdks-overview/)

- [Node.js npm `permitio`](/sdk/nodejs/quickstart-nodejs/)
- [Python PyPI `permit`](/sdk/python/quickstart-python/)
- [Java Maven `io.permit:permit-java`](/sdk/java/quickstart-java/)
- [Kotlin Maven (Java SDK) `io.permit:permit-java`](/sdk/kotlin/quickstart-kotlin/)
- [.NET NuGet `Permit`](/sdk/dotnet/quickstart-dotnet/)
- [Go Go module `github.com/permitio/permit-golang/v2`](/sdk/golang/quickstart-golang/)
- [Ruby RubyGems `permit-sdk`](/sdk/ruby/quickstart-ruby/)
- [PHP Composer `permitio/permit-php`](/sdk/php/quickstart-php/)
- [Erlang Hex `permitio`](/sdk/erlang/quickstart-erlang/)
- [C++ CMake `permit-cpp`](/sdk/cpp/quickstart-cpp/)
- [Terraform Terraform provider `permitio/permit-io`](/integrations/infra-as-code/terraform-provider/)
- [CLI npm `@permitio/cli`](/how-to/permit-cli/)

## Popular tasks

- [Check a permission](/how-to/enforce-permissions/check/)
- [Sync users](/how-to/sync-users/)
- [Write an ABAC policy](/how-to/build-policies/abac/building-abac-policy/)
- [Assign ReBAC resource roles](/how-to/build-policies/rebac/building-rebac-policies/)
- [Filter audit logs](/how-to/use-audit-logs/types-and-filtering/)
- [Manage policy with GitOps](/integrations/gitops/overview/)
- [Set up the MCP Gateway](/permit-mcp-gateway/guide/)
- Try the MCP Gateway demos

## Get help

- [Ask in Slack](https://io.permit.io/slack) Get help from the Permit team and other developers building with Permit.
- [GitHub](https://github.com/permitio) Source code and issue trackers for the SDKs, the PDP, and OPAL.
- [Status page](https://permit-io.instatus.com/) Current availability of Permit services and incident history.
- [Talk to an engineer](https://www.permit.io/demo) Architecture, scale, and rollout questions for your deployment.
