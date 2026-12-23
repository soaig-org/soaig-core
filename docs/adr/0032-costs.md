# 0032. Keep the cost of the calls by month in the database

## Context

A price for each call has to give the cost of a month, by consumer, service, route and workspace. The gateways only keep what is recent: the [activity](0011-activity.md) and the [budgets](0022-token-budgets.md) are lost when they restart. Logs and metrics have a history, but outside of Soaig, and without the price. Soaig stays light: those who do not need costs must not pay for them.

## Decision

- The price is a plugin, `pricing`. It says which calls count, and the gateway only offers a counter to the SDK. Without the plugin, nothing is counted, sent or written.
- The gateways count, and send their totals since they started. The control plane remembers the last totals of each start of a gateway and adds the difference, in one transaction. A lost, repeated or late report changes nothing. Sending differences would need a proof that each one arrived once.
- The counts have their own call in the protocol, with an answer. The status report has none: the agent would not know what is saved.
- A gateway that stops leaves its totals in a file, that the agent sends at once or at the next start. Every deployment stops gateways: without this, each one would lose up to 10 seconds of calls.
- The database holds one line for each month, consumer, route and price, whatever the number of calls. It keeps names, not references: the cost of a consumer stays after its deletion.
- The control plane multiplies with the exact numbers of PostgreSQL, and never rounds.
- Months are in UTC, everywhere. Currencies are never converted.

## Consequences

- It is an estimate, not an invoice. A gateway that is killed loses the calls of the last 10 seconds, or more if the control plane was away.
- A gateway stops up to 3 seconds later when the control plane does not answer.
- A price is applied when the call happens. A mistake cannot be corrected afterwards: the month keeps a line with the wrong price.
- A full counter refuses new pairs of a consumer and a route, and says so in the logs. It never forgets one.
- The gateways keep their counts for 38 days, and the control plane leaves out the months before the last one. It can then forget the reports of the gateways that left after 70 days, without counting a call twice.
