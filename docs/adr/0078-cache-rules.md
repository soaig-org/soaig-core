# 0078. Choose what the cache keeps with the conditions of the plugin waf, without regular expressions

## Context

`response-cache` keeps every answer of the service, route or consumer that it is on. To leave a path out, or to keep the answers of another for longer, the administrator had to write a route for each case. Caches such as the one of Cloudflare have rules for that. The plugin `waf` already has rules with conditions ([0055](0055-conditions-of-waf-rules.md)).

## Decision

- `response-cache` has `rules`: `conditions` written as in `waf`, then `cache` and `ttl`. An administrator learns one way to describe a request.
- The names of the fields and of the operators are the ones of `waf`, for the fields that a cache needs: the path, the parameters, the headers and the cookies.
- `matches` is left out. `waf` runs regular expressions in another process, with an engine whose time grows with the text only. The gateway only has the ones of nginx, where some expressions take seconds on a text chosen by a client, and the worker serves nobody meanwhile. The operator `wildcard`, where `*` stands for any text, reads the text once.
- The negation is in the operator, such as `not_equals`, and not in an option `not` as in `waf`: a condition reads as a sentence, in a file and in the form of the portal.
- The first rule that matches decides, and the rest of the configuration applies when there is none. A rule without conditions, at the end, changes what happens to all the other requests.
- A rule chooses among the answers that the service lets the gateway keep. It never keeps one with `no-store`, `private` or `Set-Cookie`.
- `ignore_query_names` is for the whole plugin, not for a rule. A change must forget the answer of its address, whatever the rule that kept it.

## Consequences

- The configurations that exist work as before.
- The code of the conditions is in the plugin, in Lua, and the one of `waf` is in Rust. A field or an operator added to one is not in the other.
- A gateway with an older plugin ignores the rules, and keeps the answers that they leave out. The gateways are updated first.
