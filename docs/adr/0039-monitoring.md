# 0039. Find the problems with fixed rules, in the control plane

## Context

The control plane receives every 10 seconds the state of each gateway, how the services answer, the attacks and the quotas. A person sees them in the portal, if they look. Nothing says that something is wrong now, when it began, or that it has ended.

## Decision

- With `SOAIG_MONITORING=on`, the control plane reads these reports every 10 seconds and applies fixed rules, in [`rules.go`](../../controlplane/monitoring/rules.go). There is no setting and no model: the same reports always give the same problems. It is off by default, and then costs nothing.
- A problem opens when two passes in a row see it, so that one late report opens nothing. It ends after three minutes without it, so that a service that hesitates does not open ten problems.
- The table `problems` keeps them, and the ones that ended for seven days. The times are there and not in memory: several control planes see the same problems, and a restart loses nothing.
- `GET /v1/problems` and the metric `soaig_problems` show them. A user sees the problems of the workspaces that they read, and of the clusters that serve them. Wrong passwords, refused gateways and new administrators are for the administrators.
- A message only holds names of the configuration, names that a certificate or Kubernetes proves, and numbers. It never repeats a path or a field of a request, which an attacker chooses.
- A token may have the scope `monitoring`. It opens the problems, the metrics and `/mcp` ([0040](0040-mcp-for-operators.md)), and nothing else: Prometheus or an agent does not need to read the configuration.
- The last ephemeral gateways of a silent cluster stay known for a day instead of an hour. Without them, a cluster that is down looks like one that never had a gateway.

## Consequences

- An alert still leaves through Prometheus and Alertmanager, which know how to wake somebody up. The control plane sends no message by itself.
- The control plane does not watch itself. When it is down, its metrics are missing, and that is the alert to write.
- The rules of attacks count by hour, as the reports of the gateways do ([0020](0020-findings.md)). A wave shorter than that is seen, but its end takes up to an hour and ten minutes.
- An older version of the control plane does not know the scope of a token, and would give it all the rights of its user. After a return to an older version, delete these tokens.
