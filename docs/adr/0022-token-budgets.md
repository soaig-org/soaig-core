# 0022. Report the token budgets from the counters of the gateways

## Context

The plugin `token-budget` refuses a consumer that used all its tokens. Nobody could see it coming: the consumption was in the headers of each answer, and in the metrics, without the limit beside it. The counters are in the memory of the gateways and, with `shared`, in a Redis that the control plane does not know.

## Decision

- The gateways tell, as for the [activity](0011-activity.md). The status report carries the budgets used in their current window, and the control plane joins the reports for `GET /v1/token-budgets`. It does not connect to Redis: a cluster may have its own, out of its reach.
- The counter that refuses the calls is the one that is reported. A second count could disagree with it.
- Gateways of one cluster that share their counts all give the total: the control plane keeps the one that used it last. It adds the counts of gateways that count alone, and those of different clusters.
- A consumer reads its own budgets on the route of the model, with the key that it already has. The Admin API stays closed to consumers.
- Only the current windows are there. History belongs to the metrics and to the logs.
- Clients without consumer are left out: their number has no limit, and their addresses would reach the control plane.

## Consequences

- The list is up to 10 seconds late, and one gateway reports 2000 budgets at most.
- A consumer without any call in the window is missing. So is the count of a gateway that restarted without `shared`.
- Clusters that share one Redis have their counts added twice.
- The status report may reach 3 MiB, under the 4 MiB that the control plane reads.
