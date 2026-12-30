path: /sdk/java/quickstart-java/
title: Check permissions with the Java SDK

# Check permissions with the Java SDK

Connect a Java application to Permit.io, sync a user, and call `permit.check()` to allow or deny a request. This quickstart is for backend developers who have a Permit.io policy and want to enforce the policy from Java code.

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

## 3. Install the Java SDK and check permissions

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

## 4. Confirm the check in the audit log

Open the **[Audit Log](https://app.permit.io/audit-log)** screen in the Permit dashboard. Each permission check from your application appears as an entry with the user, the action, the resource, and the decision.

If the check doesn't appear in the audit log, see [Troubleshoot audit logs](/how-to/use-audit-logs/troubleshooting/).

## Guides for the Java SDK

Each guide has examples for one part of your application:

| Task | Page |
| --- | --- |
| Set the PDP address, timeouts, the default tenant, proxies, and logging | [Configure the Java SDK](/sdk/java/configuration/) |
| Check one permission, a list, a URL, or all tenants, and list the users who have access | [Permission checks with the Java SDK](/sdk/java/permission-checks/) |
| Protect the routes of a web application | [Check permissions in Spring Boot, Ktor, and servlet apps](/sdk/java/web-frameworks/) |
| Deny access when a check fails, and control retries | [Handle errors and retries in the Java SDK](/sdk/java/errors-and-retries/) |
| Sync users, and assign and remove roles | [Manage users and roles with the Java SDK](/sdk/java/users-and-roles/) |
| Give roles to groups of users | [Manage user groups with the Java SDK](/sdk/java/groups/) |
| Read long lists | [Lists and pagination in the Java SDK](/sdk/java/lists-and-pagination/) |
| Change many objects with one call | [Bulk operations with the Java SDK](/sdk/java/bulk-operations/) |
| Test your application without a PDP | [Test code that uses the Java SDK](/sdk/java/testing/) |
| Find the cause of an exception or a wrong decision | [Troubleshoot the Java SDK](/sdk/java/troubleshooting/) |
| Use the SDK from Kotlin | [Check permissions from Kotlin with the Java SDK](/sdk/kotlin/quickstart-kotlin/) |
| Move from `io.permit:permit-sdk-java` | [Upgrade the Java SDK to version 3](/sdk/java/upgrade-from-v2/) |

## Next steps

- [Sync users and assign roles](/how-to/sync-users/) so checks evaluate your real users.
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/) with tenants, attributes, and relationships.
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/).
- [Java SDK API reference](https://permitio.github.io/permit-java/): the Javadoc of every class and method.
- [Compare SDK features by language](/sdk/sdks-overview/).
