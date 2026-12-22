# 0009. Group gateways in clusters that serve some workspaces

## Context

In a company, one control plane serves many projects, and each runs its own gateways. Until now every gateway received the whole configuration: a project could read the routes and the consumers of all the others.

## Decision

- A cluster is a group of identical gateways, named by the project that runs them (`SOAIG_CLUSTER`). An administrator gives it one or more workspaces, and it receives their content only.
- The name alone gives nothing: it must be the one that the identity of the connection proves. Outside Kubernetes, the gateways of a cluster share a certificate whose organizational unit is `cluster` and whose common name is the one of the cluster. In the Kubernetes of the control plane, the cluster lists its service accounts.
- The agent draws an identifier at its first start, and the gateway is named `<cluster>.<identifier>`. A pod keeps the name of the pod. Both leave the list after an hour of silence.
- A cluster that nobody declared appears in the list when it connects, without workspace. Its gateways have an empty configuration until an administrator decides.
- The published snapshot stays whole, and holds the list of the clusters. The control plane derives the part of each cluster from it, once for each version, and signs it. It checks the signature of the whole first.
- The version is the same for everyone. It increases for every gateway at each change, even when the part of a cluster stays the same.
- A gateway without cluster receives everything, as before.

## Consequences

- A gateway that is stolen only reveals the workspaces of its cluster.
- The whole snapshot is still checked at once: two workspaces of a cluster never conflict.
- Plugins of the `default` workspace that apply to requests without route only run in the clusters that serve it.
- When the account of a pod moves to another cluster, the control plane closes its connection at the next publication. The pod comes back under its new cluster.
