# 0020. Show what the plugins found suspicious, over one day

## Context

The plugin `waf` starts in a mode that only detects. Someone has to read what it finds, tell the attacks from the harmless requests, and add exceptions before it can block. The findings were in the logs of each gateway and in the plugins that send logs: without a log platform, nobody reads them.

## Decision

- The gateways tell, as for the [activity](0011-activity.md). They count the suspicious requests by route and by hour, count the rules that matched, and keep the last 20 requests of each route. The status report carries them, and the control plane joins the reports for `GET /v1/findings`.
- They keep one day, in dictionaries of fixed size. A period this long shows a whole cycle of traffic. History belongs to the metrics and to the logs: a table of attacks in PostgreSQL would let any client make the database grow.
- The counts have a dictionary of their own. The details, whose size depends on the clients, cannot push them out.
- The limits are by route, so that a scan of one route does not hide the requests of the others.
- A request is described by its identifier, method, path, client address, consumer and the names of the fields that matched. The values are not there, nor the query.
- Plugins use `soaig.findings.record`. It names no plugin: another one can report too.
- The Admin API only shows the workspaces that the caller reads, and a cluster only speaks for its own.

## Consequences

- A gateway that restarts forgets what it found, and one that left is not counted any more.
- The page is up to 10 seconds late.
- The addresses of the clients of suspicious requests reach the control plane, for a day.
- When a scan matches many rules on many routes, the oldest details leave before the end of the day.
