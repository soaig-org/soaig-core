# 0100. Show the requests live, and capture them only while somebody watches

## Context

Somebody who publishes an API, or who looks for a problem, wants to see the requests arrive: which path, which status, how long. The reports of the gateways only hold counts. The access log holds each request, but it is on each gateway, and a team often has no access to it. `http-log` sends it to another system, that must be installed first.

Three things make it delicate:

- a gateway may answer thousands of requests each second, and nobody reads that many;
- a request may hold secrets and personal data;
- the control plane may have several instances, and the one that a browser asks is not always the one that a gateway is connected to.

## Decision

The page Fleet of the portal has a live view. It reads `GET /v1/traffic/requests` every second.

Capture on demand:

- Reading the requests creates a watch, that lasts 10 seconds and that each new reading keeps. It holds the filter: cluster, workspace, service, route.
- The control plane sends the watches to the gateways on the stream that is already open. Without a watch, a request costs one comparison, and nothing leaves the gateway.
- A gateway captures 50 requests each second for each watch at most, and counts the others. The portal says how many are missing.

What a request shows:

- The time, the method, the host, the path, the status, the duration, the address and the country of the client, the route, the consumer and the identifier of the request. Never the query, a header or a body: this is where the secrets are.
- Each person sees the workspaces that they may read. Only an administrator sees the requests that no route accepts, because they belong to nobody.

Where it goes:

- The requests stay 10 seconds in PostgreSQL, in tables that it does not write in its journal. Every instance of the control plane reads them there. They are in no backup made from the journal, and a crash of the database empties them.
- The portal asks again and again instead of keeping a stream open. The tokens, the rights and the proxies work as for the rest of the API.

It is in the core, not in a plugin: it must show what no route accepts and what a plugin refuses, and it works without changing the configuration. It keeps to the limits of [0080](0080-limits-of-the-designs.md). A person asks for it, it changes neither the traffic nor the configuration, and the control plane learns nothing about the state of a gateway.

## Consequences

- A request shows one to three seconds after its answer. A stream or a WebSocket only shows when it ends.
- With a lot of traffic, the view is a sample. It neither counts nor proves anything: the access log does.
- There is no history. What nobody watched was not captured.
- The path may hold an identifier of a person. Who can read a workspace sees it, as in its access log.
- Each instance of the control plane reads the watches every second, one short query.
- The requests of a gateway older than 0.14.0 do not show.
