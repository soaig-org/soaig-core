# 0049. Keep one list of providers in llm-proxy

Replaces the first point of the decision [0026](0026-fallback-between-services.md): where the other providers are listed. The rest of it stays.

## Context

`llm-proxy` has two ways to name the providers that replace one another. `fallbacks` came first and completes the service of a route. `providers` came with the paths of a plugin: it is the whole list, and brings the services, the route and the `key-auth` with it. Two options for one need make a choice to explain, two examples to maintain and two paths in the code. Versions 0.5.0 and 0.6.0 have both, so saved configurations may use `fallbacks`.

## Decision

- `providers` is the only list to use. `fallbacks` is deprecated: `deprecated` in its schema, and a description that names its replacement.
- It works as before until version 1.0, which removes it. No configuration is refused or changed before.
- The same steps apply to any option of a plugin that is given up.

## Consequences

- The documentation shows `providers` only, and the README of the plugin explains how to move.
- `providers` cannot give other options to a consumer, nor turn `stream_usage` off for a service of the workspace. If someone needs one of them, it is added there before 1.0.
- Who upgrades to 1.0 without moving has a configuration that is refused, with the name of the option.
