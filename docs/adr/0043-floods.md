# 0043. Limit the requests in progress by address, and ban the ones that insist

## Context

`rate-limiting` counts the requests that arrive. A client that keeps slow requests or streams open passes no rate, and uses up the services all the same. A client that ignores its 429 goes on for as long as it wants, and each refusal costs an authentication and counters. `ban` only knew the attacks that `waf` refuses ([0030](0030-bans.md)).

A gateway cannot stop an attack that fills the Internet connection in front of it.

## Decision

- A plugin of its own, `connection-limiting`, counts the requests in progress by address, before the authentication. nginx has `limit_conn`, but its limits are in the file of nginx: they cannot change by route without a reload.
- The counter of a request belongs to the hour when it began. The limit looks at the current hour and the one before. A worker that crashes never gives back what it counted, and this makes it forgotten.
- `rate-limiting` and `connection-limiting` tell the other plugins about a request that they refuse to an address, with `soaig.findings.note`. The page Security does not show it: a busy day is not an attack.
- `ban` counts these requests when its option `refusals` is set, and never without it.
- Only the limits by address count. A consumer has a key, which can be removed. The limit of a route refuses everybody, the honest clients first.
- An address that only passes its limits is not reported to AbuseIPDB. The report is public, and this may be a mistake in a program.

## Consequences

- A stream longer than one to two hours is not counted any more.
- Each gateway counts its own requests in progress. The refusals are shared through Redis, as the attacks are.
- The addresses behind a load balancer that was not declared are private most of the time: `connection-limiting` leaves them without limit by default, as `ban` does.
- An attack from many addresses, each below its limits, passes.
