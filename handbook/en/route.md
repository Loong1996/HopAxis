# Create a forwarding route

Start with a single TCP entry and a test application you control. Add more entries or intermediate relays after you verify the first response. Replace the example domain and ports below with your own.

## Build a direct path

1. Check that the entry Node is online and port `20001` is available. Verify the destination application at `service.example.org:443` from that host.
2. Create a template with driver `native`, TCP and your entry Node. Allow only your test client's IP. Turn on entry metering if needed.
3. Create a route from the template. Set the target and request port `20001` or automatic allocation. Check the proposed listener, route, conflicts and affected Nodes.
4. Confirm and wait for every affected Node to acknowledge. From an allowed client, connect to the published endpoint using the application's actual protocol. Verify its response and the entry counters.

## Read the overview

In Classic, **Map** shows the selected path. The Guangzhou and Shanghai entries in this example share a Hong Kong IX relay. Use **List** to sort by port or usage. On a phone, select a route to see the path, allowlists and diagnostics. A successful TCP handshake alone cannot confirm an application response. For UDP, send a request and check for its reply.

![Five example routes in Classic with a shared relay on the selected route](../../docs/images/classic-desktop-en.png)

[Open the phone view](../../docs/images/classic-mobile-en.png)

## Add entries and relays

| Goal | Setting |
| --- | --- |
| Use the same port on several entries | Create an [entry group](../../docs/groups.md) and check that the pools overlap |
| Use a different IX per entry | Define each path in the template and set the destination once on the route |
| Keep a fixed entry and switch IX exits | Choose native forwarding and failover with 2–8 direct exits. Set warning, exclusion and optional disconnect thresholds for each IX under Node dispatch quotas. |
| Join saved tunnels | Order members in a [forwarding group](../../docs/forward-groups.md) and preview adjacent endpoints |

For a managed hop, leave the outbound IP blank on the upstream node to allow every DNS address of the matching family. Use a hostname you control. Upgraded peers also verify the source seen by the relay. Open **Automatic relay sources** in the template details to check the result. Enter one explicit IP to override automatic updates.

A failed fixed hop blocks that path. When using NAT port mapping, give clients the confirmed public endpoint.

## Change or undo a route

Check the per-item preview before a bulk change. For eligible direct TCP paths, try one rule first and verify all its entries. If a test fails, stop the remaining work, inspect what changed and preview recovery in the [batch manager](../../docs/batch.md).
