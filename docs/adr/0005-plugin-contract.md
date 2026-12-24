# 0005. Give plugins a small, versioned SDK

## Context

Plugins are the reason to use Lua, and third parties will write them. If they reach into the gateway, no internal change is possible any more.

## Decision

A plugin is a folder with `handler.lua`, `schema.json` and `plugin.yaml`. It uses `require "soaig"` and nothing else of the gateway. That module follows semantic versioning, and `plugin.yaml` declares the versions it supports.

`schema.json` is a JSON Schema: the Admin API, the command line and, later, forms of the portal use the same file.

The operator lists the plugins that a gateway may load in `SOAIG_PLUGINS`. A gateway does not start when one is missing. A plugin that crashes while it decides whether a request may pass blocks that request.

## Consequences

- Plugins run in the process of the gateway. They are trusted code: review them before allowing them.
- The declared range of versions is enforced when a package is installed, see [0038](0038-packages-of-plugins.md), and not when the gateway loads a plugin.
