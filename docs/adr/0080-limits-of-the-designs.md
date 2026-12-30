# 0080. Keep the limits that the earlier designs chose

## Context

Several records refuse the same kinds of things, each for its own feature. [0035](0035-order-of-the-plugins.md) prefers a number to "before key-auth". [0039](0039-monitoring.md) has fixed rules and no action. [0004](0004-compiled-router.md) and [0055](0055-conditions-of-waf-rules.md) prefer fields to a language. Each of these choices keeps the gateway small, makes what it does easy to predict, and lets it serve without the control plane.

A new feature can undo one of them without noticing, because nothing lists them in one place.

## Decision

These limits apply to every new feature. A change that needs to cross one comes with a new record.

Order of the plugins:

- The place of a plugin is a number, fixed when the configuration is loaded. Nothing says "before" or "after" a named plugin or a group of plugins: there is no cycle to detect.
- A plugin never declares a condition for its own execution, such as a level of traffic or a delay. The configuration decides where a plugin runs.
- The order never changes during a request, nor from one request to the next.
- If a plugin names the plugins that it needs, this only warns in the portal. It never moves a plugin.

Control plane and gateways:

- The control plane observes and tells. It never changes the configuration or the traffic by itself, and it learns no reference of performance: the same reports always give the same problems.
- What reacts by itself, such as a ban, a health check or a fallback, is decided by one gateway, about its own requests.
- A tool for an agent that changes something, if one comes, does one action that a person or an agent asked for. The control plane never chains actions.
- A gateway says which version of the configuration it runs, as a number. The control plane never asks a gateway for its state, and never compares a hash of what a gateway holds.
- A gateway never reads the database, and never gives a plugin to another gateway. Plugins come from the control plane or from the folder of the gateway.
- Messages about what happens, such as emails, events for a SIEM or webhooks if they come, leave from the control plane. A gateway runs no code because the control plane had an event.

What describes an API:

- An OpenAPI document, and any documentation, is given by a person. Nothing is written from the requests that the gateway sees: a client chooses what they hold.
- The services are the ones of the configuration. They are not discovered from the traffic or from source code.
- A route matches on fields. There is no language of expressions for the routes; the rules of the plugins stay lists of conditions that a JSON Schema checks.
- `request-validator` has one engine. No option chooses another one.
- No engine of policies runs inside the gateway. If one is needed, it is a service that a plugin calls.

## Consequences

- Some requests will be refused, or will need a record: "run this plugin after that one", "repair this by itself", "write the documentation from the traffic".
- An order that depends on another plugin is still possible for an administrator, with the `priority` of [0035](0035-order-of-the-plugins.md).
- A review can name this record instead of explaining each limit again.
