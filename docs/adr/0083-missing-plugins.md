# 0083. Let an administrator install the plugins that an update takes away

## Context

[0081](0081-minimal-core.md) takes plugins out of the image. An installation that uses one of them must find it in the marketplace, or its gateways refuse the configuration.

A trial with the images of version 0.11.0 showed two cases. When the plugins are installed before the update, the new gateways run the same versions, and nothing is lost. When they are not, the gateways in place keep their configuration, but a new one has none and answers 503. The control plane then refused to install a plugin as long as another one was missing: with two of them, nobody could repair it.

The control plane could install them itself when it starts. But it would download and run code that nobody asked for, and [0080](0080-limits-of-the-designs.md) says that it never changes anything by itself.

## Decision

- An administrator installs the missing plugins. The control plane never does it alone.
- They can be installed one after the other. As long as one is missing, nothing is published: the gateways keep what they have. The last one publishes the configuration.
- `GET /v1/installed-plugins` lists what is missing, so that a client can show it and install it in one action.
- `soaigctl plugin missing` compares a control plane with the image that `soaigctl` comes with. It works before the update, with a control plane of the previous version, because it only reads what the Admin API already had. `--install` installs them.
- `soaigctl plugin download` copies packages in a folder with a catalog that lists only them, for a network without access to the Internet. It checks the signatures. `SOAIG_MARKETPLACE` and `soaigctl plugin install --from` read this folder.

## Consequences

- The recommended update has one more step: install the missing plugins, then update.
- After an update without this step, no change of the configuration is accepted until the plugins are installed.
- A gateway without a control plane does not know the marketplace: its operator installs each plugin in its folder.
