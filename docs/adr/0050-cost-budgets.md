# 0050. Stop the calls over a budget with the totals of the control plane

## Context

A call to an outside API may be expensive. The plugin `pricing` tells what a month cost ([0037](0037-costs.md)), afterwards. One wants to give an API a budget, and choose what happens when it is spent: a warning, or a stop. Several gateways spend the same budget, and must keep serving when the control plane is down.

## Decision

- The budget is an option of the plugin `pricing`, not another plugin: it needs the price, the currency and the scope that are already there. Without a budget, nothing changes on the path of a request.
- A budget covers every call of its scope, even those that a more specific setting prices differently. The rule of the plugins, where the most specific setting replaces the others, would let a consumer with a price of its own spend without limit.
- By default, a budget only warns. The control plane compares it with the costs that it already holds, and opens a problem ([0039](0039-monitoring.md)), which may leave by email ([0041](0041-alerts-by-email.md)). The gateways know nothing of it.
- With `block`, the snapshot gives the budget to the gateways. Each one holds the price of a call before it leaves, and gives it back if the call does not count. It answers 429 once the budget is spent, until the next month.
- The gateways share what they spend through the control plane, not through Redis: the answer to the report of the costs holds the total of the month. Each gateway adds what it has spent since this report.
- A gateway that starts, or receives a configuration, asks for the totals at once.

## Consequences

- One gateway goes over a budget by the price of one call at most. Several gateways may add what the others spent for about 10 seconds, the time between two reports.
- When the control plane is down, a gateway goes on with the last total that it received and its own calls. The budget still stops it, later than it should. A gateway that also restarted only knows what it has counted since.
- In standalone mode, `block` works for each gateway alone, since its start, and `alert` does nothing.
- To let the calls pass again before the end of the month, raise the budget or choose `alert`.
- A budget is in one currency. The calls with a price in another one do not count, and are still refused once it is spent.
- It limits the estimate of Soaig, not the invoice of the provider.
