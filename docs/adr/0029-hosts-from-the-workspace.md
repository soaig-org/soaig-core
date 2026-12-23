# 0029. Give the hosts of the workspace to the routes that name none

Replaces one rule of [0021](0021-hosts-by-workspace.md): each route of a workspace with a list had to name its hosts.

## Context

A workspace either serves all the incoming traffic, or some hosts. With 0021, the administrator who gave it a host then had to ask each `editor` to write this host in every route, and again at each change. The configuration of a workspace could not be the same in two environments that only differ by their host.

## Decision

- In a workspace with a list, a route without host serves every host of the list, exactly as if it named them. Without list, it serves every host, as before.
- The document of the route stays without host. The control plane writes the hosts in the snapshot, so the route follows each change of the list, and the gateways receive it at once.
- An empty list still refuses every route. In a snapshot, a route without host serves every host: the opposite of what the administrator asked.
- The other rules of 0021 stay: a route that names hosts may only name those of the list, and a list that such a route breaks is refused.

## Consequences

- An administrator can give hosts to a workspace whose routes name none, without touching the routes. Until now this was refused.
- To remove a list, or to change it, changes the traffic of these routes. Whoever removes one opens them to every host.
- A gateway compares the host before the path. When a workspace receives a list, its routes without host become as strong as those that name the same host, and the longest path wins between them.
- The gateways need no update: they receive routes with hosts, as before.
- A control plane of version 0.4.0 or earlier refuses every change while a workspace with a list has a route without host. This matters when two versions run together, or to go back to an older one: name the hosts in these routes first.
