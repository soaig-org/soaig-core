# 0001. Separate the gateway from the control plane

## Context

A gateway sits on the path of every request. An administration service changes often, talks to a database and has users to authenticate. Together, a failure or a vulnerability of the second one reaches the first.

## Decision

Two processes, two images. The gateway (OpenResty and Lua) serves requests from memory and has no access to the database. The control plane (Go) owns the Admin API, the database and the distribution of the configuration.

A gateway keeps its last configuration on disk. It serves traffic, and even restarts, without the control plane.

## Consequences

- An outage of the control plane or of PostgreSQL stops configuration changes, not traffic. `tests/resilience.sh` checks it.
- Changes reach the gateways a moment later, not in the same transaction. The Admin API gives the version that each gateway runs.
- A gateway can also run alone, on a snapshot compiled from a file.
