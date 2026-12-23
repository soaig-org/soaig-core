# 0031. Let an administrator choose the plugins of each workspace

## Context

Soaig stays light when a feature is a plugin that only those who need it use. Until now, each `editor` could configure every plugin that the control plane knows, in their workspace. `SOAIG_PLUGINS` limits those that a gateway loads, but a gateway may serve many workspaces.

## Decision

- An administrator may give a workspace a list of plugins. Without list, every plugin is allowed. That is the state of every workspace after an update, so nothing that works stops. An empty list allows none.
- The list says what may be configured. It enables nothing: a plugin still costs nothing on a route until someone configures it there.
- The rule holds for everyone, administrators included, and for the declarative file. A disabled plugin counts: an `editor` could enable it.
- A list that leaves out a plugin in use is refused, with the name of each object that uses it. To remove them at once could open a route that `key-auth` protects, and to keep them would leave a list that is not true.
- A name in the list must be a plugin that the control plane knows, or a mistake would pass for a choice.
- The control plane checks the lists in the transaction of each write, as it does for the hosts of [0021](0021-hosts-by-workspace.md). The gateways do not know them: a snapshot only holds plugins that respect the lists.
- `PUT /v1/workspaces/{workspace}` changes the limits that the document names, and keeps the others. A script written for the hosts does not remove a list of plugins without knowing it.

## Consequences

- The gateways need no update.
- A new plugin is allowed at once where there is no list, and must be added to the others.
- A plugin without scope in the workspace `default` still runs on the requests that match no route, whatever the lists of the other workspaces.
- `GET /v1/plugins` still lists every plugin: it describes what the control plane knows. The portal only offers those of the workspace.
- A gateway whose `SOAIG_PLUGINS` leaves out an allowed plugin still refuses the configuration that uses it. The two settings protect different things: what a gateway loads, and what a team may do.
- `soaigctl validate` works without the control plane and cannot know the lists. `soaigctl apply --dry-run` checks them.
