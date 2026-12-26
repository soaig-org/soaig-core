# 0066. Let the administrator force the duration of a cached answer

Replaces a part of [0032](0032-response-cache.md): the service no longer always has the last word on the duration.

## Context

`response-cache` follows the `Cache-Control` and the `Expires` of the service, and `ttl` only counts when it says nothing. Many services send `no-cache` or `max-age=0` without a reason, because their framework does. An administrator who cannot change such a service could not cache it.

`Cache-Control` says two different things: how long an answer stays good, and who may store it. A wrong duration gives an old answer. A wrong sharing gives a client the answer of another.

## Decision

- The option `force_ttl` of `response-cache`, off by default, makes `ttl` replace everything that the service says of the duration: `max-age`, `s-maxage`, `no-cache`, `Expires` and `Age`.
- It never replaces what the service says of the right to store. An answer with `no-store`, `private` or `Set-Cookie` is not kept, and `Vary` still separates the answers.
- The client receives the `Cache-Control` of the service, unchanged. The forced duration is for the gateway alone.

## Consequences

- The configurations that exist work as before.
- A service that sends `no-store` on everything still cannot be cached. `Cache-Status` shows it: `fwd=miss` without `stored`.
- An administrator can serve an answer that the service wanted to check each time. The description of the option says it.
