# 0034. Let a plugin have paths of its own, and bring its services

## Context

To put a provider of models behind the gateway, one had to write a service with its address, a route, a plugin `key-auth` so that nobody else spends the money, and then `llm-proxy`. The first three are the same for everyone, and forgetting the third one opens the account of the provider to the world.

A special case for `llm-proxy` in the core would fix this one, and only this one.

## Decision

- The document of a plugin may have `paths`, and `hosts` with them, when its manifest has the scope `paths`. It then has no `service`, `route` nor `consumer`: it serves these paths itself.
- The manifest lists the `services` that the plugin knows. A field of its configuration marked `"x-soaig-entity": "service"` may name one without anyone creating it. A service of the workspace with the same name wins, so that an address or a timeout can always be changed.
- The compiler adds what is missing: these services, and a route with the name of the plugin, on its paths, to the first service that is not turned off. **None of it is stored.** The snapshot has no new kind of object, and the gateway sees an ordinary route. The rules on hosts apply to it.
- The manifest may name a `guard`, the plugin that protects these paths. For `llm-proxy`, it is `key-auth`. The compiler adds it on the route, unless the workspace has its own `key-auth` on this route, or a `jwt` that runs there. To open the paths, write a `key-auth` on this route and turn it off: it takes a decision, never an omission.
- `GET /v1/workspaces/{workspace}/provided` lists what the plugins bring, with the name of the plugin. Nobody can change these objects: they follow the plugin.
- `"x-soaig-scopes"` in a schema keeps a field for some scopes, because an option that makes sense with paths may not on a service.
- A plugin may say which secrets its configuration needs, with a function `secrets`. The gateways report the ones they do not find, by name only, and the Admin API lists them.

## Consequences

- One object is enough to call five providers, and removing it removes everything. This is refused while another plugin names its route.
- Turned off, the plugin keeps its paths and they answer 503, as a disabled route does: the requests do not fall on another route.
- A plugin with a wrong path, or whose name is already the one of a route, is refused with the name of the plugin in the error.
- Nothing changes for a plugin on a service or on a route.
- A gateway older than this version refuses such a configuration and keeps the one before. Update the gateways first.
- The known addresses are in the plugin. A provider that changes its address needs a new version, or a service of the same name in the meantime.
