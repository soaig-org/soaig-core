# 0046. Install plugins with the control plane, and load them without a restart

## Context

[0038](0038-packages-of-plugins.md) defines signed packages, that `soaigctl` installs in the folder of one gateway. With a control plane, there may be many gateways, in networks that do not reach the Internet, and nobody wants to build an image to add a plugin.

nginx reads the code of the plugins when it starts. Reloading nginx would start new workers beside the old ones, which stay as long as a connection does: twice the memory, for hours with WebSocket.

## Decision

- An administrator installs a plugin through the Admin API. The control plane downloads the packages of every platform, checks them as the agent does, and keeps them in PostgreSQL. It refuses a plugin that would not run on every platform of the image: it does not know which ones the gateways have. It is the only one that needs the marketplace.
- The snapshot lists the installed plugins. The agent downloads the missing ones from the control plane before it gives the snapshot to the gateway.
- The agent checks the signature of the marketplace too. Whoever takes the control plane can change the configuration, but cannot run code of their own in the gateways.
- Each worker loads the plugins while it loads the snapshot. A request in progress keeps the functions of the version that it started with. A plugin that fails to load refuses the whole snapshot, as an invalid configuration does.
- One version of a plugin at a time, for all the workspaces: they share the gateways. What a workspace may use stays its own setting ([0031](0031-plugins-by-workspace.md)).
- Installing a version checks every configuration of the plugin against its schema, and fills in the new defaults. It takes away the defaults of the options that the version does not have, so that an administrator can go back to an older one. A configuration that is still not valid, such as one that chose the value of an unknown option, refuses the installation. A plugin still in use, or in the list of a workspace, cannot be removed, unless the image has one with the same name.
- Nothing is updated without an administrator.
- `SOAIG_PLUGINS` still decides what a gateway may run. Its default accepts the installed plugins, which `bundled` alone leaves out.

## Consequences

- The database grows by the size of the packages: a few kilobytes for a plugin in Lua.
- A module of a plugin must not start something that never ends when it is loaded: the previous version would continue beside the new one.
- Every gateway receives every installed plugin, even if its cluster does not use it.
- The gateway refuses a plugin whose range of versions leaves out its own version of Soaig. After an update of Soaig, a new gateway without a saved configuration cannot start with such a plugin: update the plugins first.
- A gateway older than 0.6.0 ignores the list, and refuses a configuration that uses a plugin that it does not have: update every gateway before the first installation.
