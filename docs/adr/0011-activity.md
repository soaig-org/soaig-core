# 0011. Learn the state of the services from the traffic

## Context

Someone who opens the portal wants to know which services answer, and who uses them. The control plane does not see the requests, and often cannot reach the services: they are in the network of the gateways.

## Decision

- The gateways tell. Each one counts the requests that it sent to a service and the 5xx answers, over the current minute and the one before. The status report of the agent carries these counts, next to the results of the health checks.
- The control plane never calls a service. It joins the reports and decides of the state: `ok`, `degraded` or `error`. Without recent request nor health check, it says nothing.
- An answer of the gateway or of a plugin, such as a refused key, says nothing of the service and does not count. A 4xx is an answer to a client: the service works.
- HTTP has no lasting connection. A consumer is active when it was authenticated and sent a request to a service in the last 5 minutes.
- The counts stay in the memory of the gateway, in a dictionary of fixed size, and the size of a report is limited. This is a picture of the present: history belongs to the metrics.
- The names of the consumers only go to the agent, not to the status port. The Admin API only shows the activity of the workspaces that the caller reads, and a cluster only speaks for its own.

## Consequences

- The state is up to 10 seconds late, and an error stays visible for two minutes at most after the last one.
- A service that nobody calls needs an upstream with health checks to have a state.
- Beyond 2000 active services, or 2000 pairs of a consumer and a service, for one gateway, some are missing.
