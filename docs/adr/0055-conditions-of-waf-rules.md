# 0055. Write the rules of the plugin waf as conditions, not in a language

## Context

A rule that an administrator writes in the plugin `waf` looks for one regular expression in one field. It cannot say "this path, except from these addresses", nor "a write without this header". Cloudflare has a language for that, with expressions on one line, and publishes its engine, wirefilter.

Four ways were compared: a list of conditions in the configuration, wirefilter, CEL (the language of Google Cloud Armor) and a language of our own.

## Decision

- A rule has a list of `conditions`, each with a `field`, an `operator`, its `values` and `not`. All the conditions have to be true, and one of the values is enough.
- The JSON Schema of the plugin checks them, as the rest of the configuration: the control plane needs no parser, and the portal shows a form without knowing the plugin.
- A rule with `field` and `pattern` stays valid. The engine reads it as a single condition.
- Two fields are new, `REQUEST_METHOD` and `CLIENT_IP`. The plugin sends the address to the engine, because the gateway knows which proxies to trust.
- A condition has one regular expression at most. The engine keeps 500 compiled conditions, so its memory has the same limit as with 500 rules. The time of the rules of a route is still a second, checked before each condition.
- wirefilter is not used: its last version on crates.io is from 2019, and nothing official reads its language in Go, where the configuration is checked.
- CEL is not used: the Go and the Rust libraries would have to agree on each expression, and its loops need limits of their own in an engine that the workspaces share.

## Consequences

- "Or" between two fields takes two rules, and there are no parentheses. If they are missed, a text could be translated into conditions.
- A gateway with an older plugin does not know the conditions, and cannot inspect the routes that use them. The gateways are updated first.
