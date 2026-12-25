# 0052. Keep what only one plugin needs in that plugin

## Context

The core of the gateway held code that served one plugin only. For `geoip`, it was the reader of the database of countries, its replacement without a restart and the counts of the map, about 390 lines. The gateway read the database even when no route used the plugin. Three things kept this code in the core: a plugin could do nothing before the first request, nothing apart from the requests, and could tell nothing to the control plane.

## Decision

- A handler may have three more functions. `init(folder)` runs once before the plugin serves, in the master process for a plugin of the image: what it reads there is shared by the workers. Its error refuses the plugin. `every_second()` runs in each worker. `report()` returns what the plugin tells the control plane: a table whose keys join `activity` in the status report. A plugin cannot replace a key that the gateway writes itself.
- `soaig.memory("my-plugin")` gives a plugin counts that the workers share, under its own keys. When this memory is full, the oldest values leave.
- The reader of the database, the file outside of the memory of Lua and the counts by country move to `plugins/geoip/`. This replaces the place that [0027](0027-countries.md) and [0036](0036-traffic-by-country.md) gave them. Everything else in these two records stays true.
- `soaig.request.country()` no longer searches. It gives the country that `geoip` found on this route, and nil on a route without it. The core already worked this way for the attacks and the bans.
- `soaig.traffic.count_country` leaves the SDK.
- The gateway refuses `geoip` before 0.3.0, with a message that says which version to install. These versions call what left the SDK: they would fail at each request instead. When the control plane sends such a version, the gateway uses the `geoip` of its image and writes a warning: refusing it would refuse the whole configuration.

## Consequences

- A gateway without `geoip` in `SOAIG_PLUGINS` no longer reads the database, and starts without it.
- A plugin of someone else can now do the same things, without a change of the core.
- A package of `geoip` 0.3.0 needs this version of Soaig, and the older packages do not load on it. An update of the gateway comes with an update of the plugin. A gateway that reads an older package in its own folder, `/etc/soaig/plugins`, does not start until the package is removed or updated.
- A plugin written by someone else that called `soaig.request.country()` on a route without `geoip` now receives nil.
- The other plugins that have code in the core, `ban`, `token-budget` and `pricing`, do not move with this record.
