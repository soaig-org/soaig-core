# 0066. Accept unsigned plugins only where the operator of the gateway agrees

## Context

Someone who writes a plugin had to put its folder on each gateway and on the control plane, then restart them, or to run a signed catalog of their own. Sending a file from the portal is simpler.

Until now, the agent only installs a package that a marketplace signed ([0046](0046-installed-plugins.md)): whoever takes the control plane cannot run code in the gateways. An uploaded file has no such signature. A key in the control plane that signs it would be worth nothing against someone who controls it.

## Decision

- An administrator sends the archive of a plugin to the Admin API. The control plane checks it as a package of the marketplace, except for the signature.
- Each gateway decides whether it runs such plugins, with `uploaded` in `SOAIG_PLUGINS`. It is not in the default value. There is no setting for this in the control plane: it would not protect the gateways from the control plane.
- The snapshot, which the control plane signs, holds the hash of the archive in a field of its own. The packages of the marketplace keep their check, on every gateway.
- An uploaded plugin is only in the snapshot of the gateways that have a route with it. The others do not have to accept it.
- An administrator chooses the workspaces that may use it. A new one has none by default. This limit adds to the lists of [0031](0031-plugins-by-workspace.md).
- It cannot have the name of a plugin of the image or of the marketplace: nobody must take it for an official one.
- The file may be replaced without a new version, because this is how one tries a change. Its hash is in the name of its folder, so that the previous configuration can come back.
- It cannot bring a program ([0051](0051-programs-of-plugins.md)): one archive must run on every processor.

## Consequences

- On a gateway that accepts them, whoever takes the control plane can run code. Do not add `uploaded` where nobody tries plugins.
- A gateway that does not accept a plugin that one of its routes uses refuses the whole configuration, and keeps the previous one. The same happens with a gateway of an older version.
- Remove the uploaded plugins from the configurations before you take `uploaded` away: a gateway that starts with a saved configuration that it refuses serves nothing.
- The workspaces share the workers of the gateway. A list of workspaces limits who may use a plugin, not the harm of a loop that never ends. Only a cluster of its own isolates a test.
- If a later version of Soaig brings an official plugin with the same name, the uploaded one still replaces it, until an administrator uninstalls it.
