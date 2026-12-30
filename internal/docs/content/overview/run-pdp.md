path: /overview/run-pdp/
title: Run the PDP (Policy Decision Point)

# Run the PDP (Policy Decision Point)

Start a policy decision point (PDP) for your application to send permission checks to: run the PDP container on your machine, or connect the SDK to the managed Cloud PDP. This page is for developers setting up Permit for the first time.

A [policy decision point (PDP)](/overview/how-does-it-work/#the-policy-decision-point-pdp) is the microservice that evaluates your policy and answers each permission check. Permit offers two kinds:

| PDP | Where it runs | Use it when |
| --- | --- | --- |
| Container PDP | A Docker container you run in your own network | You need attribute-based access control (ABAC), local enforcement APIs, or decisions next to your services |
| Cloud PDP | Permit's managed service at `https://cloudpdp.api.permit.io` | You want to start without running infrastructure, and your policies use role-based (RBAC) or relationship-based (ReBAC) access control |

For the full feature comparison, see [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

## Prerequisites

- Your environment API key. See [Get your API key](/overview/get-api-key/).
- For the container PDP: Docker. See [Install Docker](https://docs.docker.com/get-docker/).

## Start the PDP

**Container PDP**

### Pull the PDP container from Docker Hub

Pull the `permitio/pdp-v2` image:

```bash
docker pull permitio/pdp-v2:latest
```

### Run the PDP container

Replace `<YOUR_API_KEY>` with your environment API key, then run:

```bash
docker run -it -p 7766:7000 --env PDP_DEBUG=True --env PDP_API_KEY=<YOUR_API_KEY> permitio/pdp-v2:latest
```

The command sets these options:

| Option | Meaning |
| --- | --- |
| `-p 7766:7000` | Maps port `7766` on your machine to port `7000`, the PDP API port inside the container. Your application sends checks to `http://localhost:7766`. |
| `PDP_API_KEY` | The environment API key. The PDP uses it to connect to Permit and load that environment's policy and data. |
| `PDP_DEBUG=True` | Turns on debug logging in the container output. |

### Verify the container PDP is running

1. In a second terminal, run `docker ps`. The list shows a container from the `permitio/pdp-v2:latest` image with `0.0.0.0:7766->7000/tcp` in the `PORTS` column.
2. Open `http://localhost:7766/health` in a browser. A healthy PDP returns HTTP `200` with `"status": "ok"`. If a component inside the PDP is not healthy, the endpoint returns HTTP `503` with `"status": "error"` and the failing component. Check the container output for errors.

To connect the SDK to the container PDP, set the PDP URL of the SDK to `http://localhost:7766`. See [Point the SDK at the local PDP](/overview/perform-a-local-policy-check/#2-point-the-sdk-at-the-local-pdp). For logging, port, and monitoring options, see [Run the PDP as a local authorization microservice](/overview/local-authorization-microservice/).

**Cloud PDP**

### Connect the SDK to the Cloud PDP

The Cloud PDP needs no installation. Pass the Cloud PDP URL and your environment API key when you initialize the SDK. Replace `<YOUR_API_KEY>` with your API key:

**Node.js**

```js
import { Permit } from "permitio";

const permit = new Permit({
  token: "<YOUR_API_KEY>",
  pdp: "https://cloudpdp.api.permit.io",
});
```

**Go**

```go
client, err := permit.New(
	permit.WithAPIKey("<YOUR_API_KEY>"),
	permit.WithPDPURL("https://cloudpdp.api.permit.io"),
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
        PdpUrl = new Uri("https://cloudpdp.api.permit.io"),
    }
);
```

**Java**

```java
import io.permit.client.Permit;

Permit permit = Permit.builder()
    .apiKey("<YOUR_API_KEY>")
    .pdpUrl("https://cloudpdp.api.permit.io")
    .build();
```

**Python**

```python
from permit import Permit

permit = Permit(
    token="<YOUR_API_KEY>",
    pdp="https://cloudpdp.api.permit.io",
)
```

**Ruby**

```ruby
require 'permit-sdk'

permit = Permit::Client.new(
  api_key: '<YOUR_API_KEY>',
  pdp_url: 'https://cloudpdp.api.permit.io'
)
```

**PHP**

```php
use Permit\Permit;

$permit = new Permit(
    apiKey: '<YOUR_API_KEY>',
    pdpUrl: 'https://cloudpdp.api.permit.io',
);
```

**Erlang**

```erlang
{ok, Permit} = permitio:start_link(#{
    api_key => ~"<YOUR_API_KEY>",
    pdp_url => ~"https://cloudpdp.api.permit.io"
}).
```

**C++**

```cpp
#include <permit/permit.h>

permit::ClientOptions options;
options.api_key = "<YOUR_API_KEY>";
options.pdp_url = "https://cloudpdp.api.permit.io";
const permit::Client client(options);
```

To install the SDK, see [Use the Permit API and SDK](/overview/use-the-permit-api-and-sdk/).

> **Info: Cloud PDP limits**
>
> The Cloud PDP is a managed PDP that you can use in production. It does not support ABAC policies or container-only APIs such as all-tenants checks and local enforcement APIs. If your policies need those features, or your checks are latency-sensitive, run the container PDP next to your application. See [Cloud PDP capabilities](/concepts/pdp/cloud-pdp-capabilities/).

### Verify the Cloud PDP connection

Run a permission check with `permit.check()`. The check appears in the **Audit Log** screen of the Permit dashboard. For a guided example, see [Run your first policy check with the Cloud PDP](/overview/perform-policy-check-with-cloud-pdp/).

## Next steps

- [Run your first policy check with the Cloud PDP](/overview/perform-policy-check-with-cloud-pdp/)
- [Configure and monitor a local PDP](/overview/local-authorization-microservice/)
- [Check permissions with permit.check()](/how-to/enforce-permissions/check/)
- [Deploy the PDP to production](/how-to/deploy/deploy-to-production/)
