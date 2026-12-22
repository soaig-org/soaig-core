# 0017. Give the metrics of the control plane to those who sign in

## Context

A gateway that keeps an older Soaig than the control plane refuses a configuration with newer features. The control plane knows the version of every gateway, and an administrator wants an alert without opening the portal. The gateways expose their metrics on a private port, without authentication. The control plane has no such port, and its metrics name the clusters, which a user only sees when they read one of their workspaces.

## Decision

- `GET /metrics` is on the port of the Admin API and needs the same token as the rest of it. Prometheus sends one with `authorization`. The answer only holds the clusters that the owner of the token may know.
- `soaig_gateways_to_upgrade` counts, for each cluster, the gateways that run an older version than the control plane. The Admin API says the same of each gateway with `upgrade_needed`.
- This is apart from the state of a gateway, which only compares its configuration with the published one.
- Versions follow semantic versioning. One that cannot be read, such as the name of a branch, is not compared. A gateway that is offline does not count: it may be gone, or already replaced.
- The control plane compares with itself. It never asks another server whether a newer Soaig exists.

## Consequences

- During an update, the control plane comes first and every gateway counts for a while. An alert waits before it fires.
- To count the gateways of a cluster, the user of Prometheus needs the role `viewer` in one of its workspaces, which also shows the settings of its plugins.
- The token of a user lasts a year at most: Prometheus needs a new one before.
- A control plane that is behind its gateways, or behind the last release, is not signalled.
