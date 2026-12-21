# 0004. Write a router with segment prefixes and no regular expression

## Context

Routing runs on every request. Regular expressions make its cost depend on what users write, up to denial of service. Plain string prefixes let `/orders` match `/orders-old`, which surprises and has caused authorization mistakes.

## Decision

Routes match on host, path prefix, method and headers. Prefixes stop at segment boundaries. Paths are indexed in tables by host and prefix when the snapshot loads: a lookup reads one entry per path segment, whatever the number of routes.

The path is normalized once (dot segments, repeated slashes, needless encoding). The same normalized path is matched and sent upstream, so a client cannot have one path authorized and another one served.

Precedence is fixed: exact host, longest wildcard host, no host; then longest path; then priority, number of header conditions, method condition, and name.

## Consequences

- No regular expression routes. If a real need appears, they will be a separate, explicit kind of match.
- An API that gives a meaning to `//` or to an encoded letter in its paths receives the normalized form.
