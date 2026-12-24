# 0036. Count the requests by country in the plugin geoip

## Context

The portal shows how many requests arrive, not where they come from. The plugin `geoip` already finds the country of each client, for the routes that ask for it. The metrics could hold this count, but the control plane does not read them.

## Decision

- The plugin counts, with `soaig.traffic.count_country` of the SDK. A route without `geoip` counts nothing and does no extra work: the core never looks for a country alone.
- A request counts even if the plugin refuses it: the map shows what arrives. What another plugin refused before is missing.
- The gateways tell, as for the [activity](0011-activity.md). The status report carries the requests of the last hour by workspace and country, and the control plane joins the reports for `GET /v1/traffic/countries`.
- The hour moves by steps of ten minutes. A shorter period would show nothing of an API that is called from time to time.
- The core adds this country to what the plugins find suspicious and to the bans, when `geoip` found it before them. `waf` and `ban` do not know `geoip`, and the page Security of the portal shows the attacks by country without a second search.
- Only the country and the number of requests are counted, never an address.

## Consequences

- The list is up to 10 seconds late, and one gateway reports 2000 pairs of a workspace and a country at most.
- A gateway that restarts forgets its counts. History belongs to the logs, which hold the country.
- `geoip` runs before `waf`, and after `ban`. A banned address is refused before its country is looked for: its requests are not counted by country, but its ban keeps the country of the attack that caused it.
- Behind a load balancer that is not a trusted proxy, every request has the country of the balancer.
