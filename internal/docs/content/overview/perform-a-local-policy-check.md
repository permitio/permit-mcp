path: /overview/perform-a-local-policy-check/
title: Perform a Local Policy Check

# Perform a Local Policy Check

Run a permission check against a policy decision point (PDP) container on your own machine instead of the managed Cloud PDP. This page is for developers who already have a policy in Permit and want checks to run locally. Each step links to the page that owns the details.

## Prerequisites

- A Permit.io policy to check against. See [Configure your first RBAC policy](/overview/configure-your-first-rbac-policy/).
- Your environment API key. See [Get your API key](/overview/get-api-key/).
- The Permit SDK installed in your application. See [Use the Permit API and SDK](/overview/use-the-permit-api-and-sdk/).

## 1. Run the PDP container

Pull and run the `permitio/pdp-v2` container with your API key. The container listens on `http://localhost:7766`. Follow [Run the PDP](/overview/run-pdp/) and confirm that `http://localhost:7766/health` returns `"status": "ok"`.

## 2. Point the SDK at the local PDP

Initialize the SDK with `http://localhost:7766` as the PDP URL. Replace `<YOUR_API_KEY>` with your environment API key:

**Node.js**

```js
import { Permit } from "permitio";

const permit = new Permit({
  token: "<YOUR_API_KEY>",
  pdp: "http://localhost:7766",
});
```

**Go**

```go
client, err := permit.New(
	permit.WithAPIKey("<YOUR_API_KEY>"),
	permit.WithPDPURL("http://localhost:7766"),
)
if err != nil {
	log.Fatal(err)
}
defer client.Close()
```

**.NET**

```csharp
using PermitSDK;

using var permit = new Permit(
    new PermitClientOptions
    {
        ApiKey = "<YOUR_API_KEY>",
        PdpUrl = new Uri("http://localhost:7766"),
    }
);
```

**Java**

```java
import io.permit.client.Permit;

Permit permit = Permit.builder()
    .apiKey("<YOUR_API_KEY>")
    .pdpUrl("http://localhost:7766")
    .build();
```

**Python**

```python
from permit import Permit

permit = Permit(
    token="<YOUR_API_KEY>",
    pdp="http://localhost:7766",
)
```

**Ruby**

```ruby
require 'permit-sdk'

permit = Permit::Client.new(
  api_key: '<YOUR_API_KEY>',
  pdp_url: 'http://localhost:7766'
)
```

**PHP**

```php
use Permit\Permit;

$permit = new Permit(
    apiKey: '<YOUR_API_KEY>',
    pdpUrl: 'http://localhost:7766',
);
```

**Erlang**

```erlang
{ok, Permit} = permitio:start_link(#{
    api_key => ~"<YOUR_API_KEY>",
    pdp_url => ~"http://localhost:7766"
}).
```

**C++**

```cpp
#include <permit/permit.h>

permit::ClientOptions options;
options.api_key = "<YOUR_API_KEY>";
options.pdp_url = "http://localhost:7766";
const permit::Client client(options);
```

## 3. Call permit.check()

Call `permit.check()` with a user, an action, and a resource. The SDK sends the check to the local PDP, which returns `true` or `false`. For the arguments and examples with tenants, attributes, and relationships, see [Check permissions with permit.check()](/how-to/enforce-permissions/check/).

## Verify the local check

The decision appears in the **Audit Log** screen of the Permit dashboard, because the PDP uploads decision logs to Permit by default. To see each decision in the container output, set `PDP_OPA_DECISION_LOG_CONSOLE=True`. See [Print decisions to the console](/overview/local-authorization-microservice/#debug-mode).

## Next steps

- [Configure and monitor the PDP container](/overview/local-authorization-microservice/)
- [Compare the Cloud PDP and the container PDP](/concepts/pdp/cloud-pdp-capabilities/)
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/)
