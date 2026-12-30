# 0088. Let a plugin carry its description, its logo and its issues page

## Context

A plugin tells about itself in one line, its `summary`. Whoever chooses one in the portal needs more: for whom it is, what it needs, what to know before turning it on. Nothing says where to report a problem.

The logos of the official plugins are drawings in the code of the portal. A new plugin of the marketplace needs a new version of the portal to have one, and the plugin of someone else never has its own.

## Decision

- `plugin.yaml` has a `description`, in plain text, and `issues`, an address in `https`. The folder of the plugin holds `logo.svg`. The three are optional for Soaig: the plugins that exist have none.
- The marketplace asks for a description and a logo in each new version, and copies the three into its catalog, so that they are there before the installation.
- The Admin API gives them with the plugins, the logo as text. The portal has no drawing of its own, except the one for a plugin without a logo.
- Someone else may have drawn a logo, and an SVG image can hold a script. The portal only shows it as an image, from a `data:` address: a browser then runs no script and loads nothing. The Content Security Policy of the portal allows these addresses for images only.
- The control plane refuses to install a plugin whose `issues` is not an address in `https`, or whose logo is not an SVG image or has more than 16 KiB.

## Consequences

- A logo keeps its colors in both themes of the portal. It cannot follow them, because an image does not see the page around it.
- An earlier version of Soaig ignores the new fields and the new file: the same package serves both.
- A plugin installed from an earlier package has the drawing of a plugin without a logo, until its next version is installed.
- The French of the official plugins stays in the portal, with the one of their settings. The description of any other plugin is shown as its author wrote it.
