# 0025. Refuse the requests of a disabled route, instead of forgetting it

## Context

An operator wants to stop the traffic of a route or of a whole service for a while, and to start it again without writing its settings twice. The simplest way would be to leave a disabled route out of the snapshot. But the next route that matches would then take its requests: `/` would receive the ones of `/admin`, with other plugins and maybe without authentication.

## Decision

- A service and a route have a field `enabled`, true by default. A disabled service disables all its routes.
- A disabled route keeps its place in the router. The gateway answers its requests with a 503 and the code `route_disabled` or `service_disabled`, before the plugins of the route that check or count requests. The plugins that log see the refusal.
- A document that does not have the field is enabled. The ones saved by earlier versions do not have it.
- What is disabled is still checked: its references, its hosts and its plugins must be valid, so that it can always be enabled again.

## Consequences

- To let another route take the requests, delete the route.
- The refusals do not count as errors of the service.
- The health checks of the upstream continue. They tell whether the service is ready before it is enabled.
- A gateway of an older version ignores the field and keeps serving the route. Update every gateway before you rely on it.
