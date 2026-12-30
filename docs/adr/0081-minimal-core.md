# 0081. Keep the core minimal, and put the rest in plugins of the marketplace

## Context

Soaig promises to stay light. [0038](0038-packages-of-plugins.md) lets a plugin leave the image for the marketplace, and [0054](0054-geoip-outside-the-core.md) moves what only one plugin needs into that plugin. Nothing says where a new feature goes, nor which plugins the image should hold.

Without this rule, everything stays. The image of the gateway holds 37 plugins, and most of its users need a few of them. In version 0.11.0, the engine of `waf`, the one of `data-mapper` and the countries of `geoip` take 7.3 of the 24.7 MB to download, even for who uses none of them.

## Decision

The core does what every gateway needs: receive a request, find its route, run the plugins, call the service, and get its configuration. A feature that only some users need is a plugin, and a plugin goes to the marketplace unless it meets one of these conditions:

- almost every API needs it: `acl`, `correlation-id`, `cors`, `http-log`, `ip-restriction`, `jwt`, `key-auth`, `prometheus`, `rate-limiting`, `request-size-limiting`, `request-transformer` and `response-transformer`;
- the core itself configures it: `redirect` and `mock`, with `request-transformer`, for the controller of Kubernetes.

These 14 plugins stay in the image. The other ones are to leave it. For new work, the rule already applies:

- A new official plugin is not in the image. `compression` is the first one, see [0079](0079-compressed-answers.md). One more plugin in the image needs a new record.
- What a plugin needs, such as a program, a library or data, comes in its package, not in the image.
- The core gains a function for a plugin only when several plugins can use it, in the SDK.
- The image has a maximum size, in `tests/image-size.sh`, and the CI refuses a larger one. Whoever raises it says why in the same pull request.

A plugin only leaves the image once people can keep it without losing a request: the plugins that a configuration uses must be installed first, with or without access to the Internet, and the firewall before all the others.

## Consequences

- Until they leave, the 23 other plugins stay in the image and keep working as they do. This record sets the direction, not a date.
- A gateway whose configuration names a plugin that it does not have refuses this configuration. It never serves a route without its protection.
- An administrator will need one more step for some features: to install the plugin, from the portal or with `soaigctl`.
- A plugin of the marketplace changes without a new version of Soaig, and an update of Soaig does not update it.
- A change of the SDK must take the published plugins into account, because they are no longer updated with the image.
- Some code of the core still serves plugins that are to leave, such as the bans and the budgets. It is small, and moves only when there is a reason, as [0054](0054-geoip-outside-the-core.md) did.
