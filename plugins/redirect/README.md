# redirect

Sends the clients to the same path at another scheme, host or port.

```yaml
plugins:
  - name: https-only
    plugin: redirect
    config:
      scheme: https
```

Every option is in [`schema.json`](schema.json).

- A request that is already at the right address goes on to the service.
- The path and the query stay as the client wrote them.
- The plugin answers before the authentication: a key is not checked.
- Browsers remember the statuses `301` and `308` for a long time. Try with `302` first.

A redirect protects the next request, not the first one: a key sent in HTTP has already crossed the network in clear.

**Behind a load balancer that ends HTTPS, set `SOAIG_TRUSTED_PROXIES`.** Without it, the gateway sees every request in HTTP, and `scheme: https` redirects without end.
