# 0019. Reserve hosts for the workspaces that list them

## Context

Workspaces share the hosts and the paths of the gateways, and the strongest route wins, whatever its workspace. An `editor` could take the traffic of another workspace with a route on its host: decision 0008 asked to trust each `editor` with the whole gateway. With one control plane for a company, this is too much.

## Decision

- An administrator may give a workspace a list of hosts: exact ones, or `*.example.com` for all those under it, with the meaning that they have in a route.
- Each route of this workspace must then name its hosts, and the list must cover all of them. A route without host answers on every host, so it is refused.
- The hosts of a list are reserved. A workspace that does not list them cannot use them, even when it has no list itself. Two workspaces share a host when both lists cover it.
- A workspace without list has no other limit. That is the state of every workspace after an update, so nothing that works stops. An empty list is not the same: it allows no route.
- A list that an existing route breaks is refused, with the name of the route. Nothing is removed or changed in silence.
- The control plane checks the lists in the transaction of each write, on every workspace at once. The gateways know nothing of them: a snapshot only holds routes that respect the lists.
- The lists are not part of the declarative file, which an `editor` applies. They have their own operation, for administrators only, and a trace in the audit log.

## Consequences

- One list is enough to protect a workspace from routes on its hosts. The others can get theirs later.
- A workspace without list may still have a route without host, or on a wider wildcard. It is weaker than an exact route, but it receives the requests that no route of the protected host matches. To close this too, give a list to every workspace.
- The plugins of the `default` workspace that have no scope still run on the requests that match no route.
- The error that an `editor` receives says that a host is reserved, not for whom: they may have no right to know the other workspace.
- The lists apply to the whole control plane, whatever the clusters. Two workspaces that use the same host in separate clusters must both list it.
- `soaigctl validate` works without the control plane and cannot know the lists. `soaigctl apply --dry-run` checks them.
