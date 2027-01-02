# 0101. Let a plugin give the address of the client

## Context

Behind a proxy, every request comes from the address of the proxy. `SOAIG_TRUSTED_PROXIES` lets nginx find the client in `X-Forwarded-For`, for a whole gateway, from a list that the operator writes at the start.

A CDN such as Cloudflare has its own header for the visitor, its own addresses, and often serves a part of the workspaces only. What is known of one CDN belongs to a plugin, see [0081](0081-minimal-core.md). But the address is read everywhere: by the plugins that ban or limit, by the logs, by the service. nginx does not let Lua change `$remote_addr`.

## Decision

The SDK gains two functions, for any plugin that knows a proxy:

- `soaig.request.set_ip` gives the address of the client, in the access phase. From then on, `soaig.request.ip`, the access log, what the plugins report and `X-Real-IP` hold it.
- `soaig.request.peer_ip` gives the address that really connected, so that the plugin checks who speaks before it believes a header.

`X-Forwarded-For` does not change: it is the list of who spoke to whom, and the address that really connected stays at its end.

## Consequences

- The order counts. A plugin that runs before the one that calls `set_ip` sees the address of the proxy: this one needs a high priority.
- A plugin must read the address with `soaig.request.ip`, and never in the variables of nginx.
- A request that no route accepts runs no plugin: its line in the access log has the address of the proxy.
- The scheme that the client used still comes from `SOAIG_TRUSTED_PROXIES`, because the router needs it before the plugins.
- A plugin that believes a header without a check lets clients choose their address. The plugins of a route already see and change everything: it gives them no new power.
