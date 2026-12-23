# 0033. Let a configured plugin change when it runs, with a number

## Context

The order of the plugins comes from the `priority` that each one declares: authentication, then authorization, then quotas. It suits most APIs, but not all: a quota by address before the authentication also limits those who try keys, and a `mock` may answer without a key.

## Decision

- A configured plugin may have a `priority`. It takes the place of the one of its type, in every phase. Without it, nothing changes.
- The order of a route comes from the settings that apply to it. A plugin set again on the route, without `priority`, gets back its usual place there, even if the one of the workspace has another: the most specific settings replace the others as a whole.
- A plugin limited to a consumer cannot have one. The gateway only knows the consumer after the authentication, when a part of the plugins already ran, so the order is the same for every client of a route.
- A number, rather than "before key-auth": it says the place among the plugins of every level, without a cycle to detect, and the gateway already sorts by number when it loads the configuration. A request pays nothing.

## Consequences

- An order can be wrong. Before the authentication, a plugin sees no consumer: a quota by consumer counts by address, and settings for a consumer do not apply. Before `llm-proxy`, `token-budget` and `agent-guard` refuse the requests. The portal warns about the authentication; the control plane accepts, because some of these orders are useful.
- A gateway of an older version ignores the field and keeps the usual order. Update every gateway before you rely on it.
