# 0044. Publish a status page by workspace, on the port of the Admin API

## Context

A team wants to show its customers whether its services work, without giving them an account. The control plane already knows when a service fails ([0039](0039-monitoring.md)).

Whoever reads this page is anybody. The port of the Admin API is private in most installations.

## Decision

- A workspace has no page until an administrator publishes one. The administrator chooses the services, their public names and the title. Nothing else is shown: no address, no traffic, no attack, no name of the configuration.
- The page is under `/status/`, on the port of the Admin API, without authentication. A reverse proxy opens this prefix to the public and nothing else. The list of allowed addresses does not apply to it.
- The link ends with a random token. Deleting the page ends the link, and a new page has another one. The token is not hashed: it opens only what is public, and the administrator must be able to read it again.
- The page is written by the control plane, in English or in French. It has no script, and it loads nothing from another host.
- The pages are built from the database once every 10 seconds at most, whatever the number of readers, and also when it does not answer. A wrong link costs a look in the memory.
- A service is down when the problem `service_failing` is open. Availability is the share of the time without this problem, over 30 days, rounded down. The problems are kept for 31 days for this, and listed for 7.
- When no gateway reports, the state is unknown, and not down: the gateways serve without the control plane ([0002](0002-agent-and-snapshots.md)). The hours when nothing looked for problems, or when no gateway reported, do not count.

## Consequences

- When the control plane is down, its page is down too. Put a cache in front of it, or a page of another tool, if this matters.
- A failure of the gateways themselves does not lower the availability: the control plane cannot tell it from a network cut.
- A service that nobody calls and that has no health check never fails.
- An interruption shorter than about 10 seconds is not seen.
- The page answers 404 when `SOAIG_MONITORING` is off.
