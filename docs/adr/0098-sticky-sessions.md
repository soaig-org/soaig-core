# 0098. Let an upstream keep the sessions of the browsers, and prefer the least busy target

## Context

Every upstream shares its requests in turn. It does not suit two kinds of services:

- an application that keeps the sessions of its users in the memory of each server loses them when the next request reaches another one;
- when the requests last very different times, such as streams, WebSocket or reports, a target can hold many of them while another one is idle.

A plugin cannot do it: it does not choose the target, and the retries come after it. Gateways start, stop and are replaced at any time, so none of them may hold what a session depends on.

## Decision

Two fields of the upstream, both off by default. Without them, a request runs the same choice as before.

`keep_sessions`:

- A cookie names the target, and the address when the name of the target has several. Its value is a hash of what the configuration says. Every gateway computes the same one: nothing is stored nor shared, and a new gateway follows the sessions from its first request.
- Each upstream has its own cookie, with a name computed from its identifier, because several upstreams may serve one host. There is nothing to choose.
- The gateway gives the cookie when a target answers, and only if the client does not have the right one. When the target fails its health checks, leaves the configuration or does not accept the connection, another one takes the session, and the cookie changes.
- A target of weight 0 keeps its sessions and gets no new one. It is the way to stop a server without closing the sessions of its users.

`balancing: least_requests`:

- A request goes to the target that has the fewest requests in progress for its weight. Among equals, the turn decides.
- The workers of a gateway count together, in the shared memory that counts the requests in progress for `connection-limiting`. The gateways do not share these counts: an exchange with Redis would always be late, and each gateway already spreads what it receives.
- A retry takes the next target in turn. A target that refuses everything at once is never busy, and would get all the retries.

Both look at every address of a name. In Kubernetes, one target that names a headless service is enough for all its pods, and the pods that come and go need no change of the configuration.

## Consequences

- With `keep_sessions`, the targets do not get equal shares: a session stays where it began, whatever the load. With both fields, only the new sessions go to the least busy target.
- What a server keeps in its memory is still lost when it stops. A session in a shared store remains better, when the application can have one.
- A client without cookies, as most API clients are, begins a session with each request.
- Anyone can write this cookie and choose a target among those of the upstream. It gives no other right.
- The cookie hides the addresses from a reader, not from someone who already knows the identifier of the upstream and tries them all.
- The controller of Kubernetes sends the requests to the address of each service, and Kubernetes then chooses the pod. These fields do nothing there.
- `compression` does not compress the answers to the requests that have a cookie, unless its option `with_cookies` is on. The browsers now have one.
- `soaig.service.call`, for the plugins, still takes the targets in turn.
- A gateway older than 0.13.0 ignores these fields, and shares the requests in turn. Update every gateway before you rely on them.
