# key-auth

Identifies the consumer from an API key.

```yaml
consumers:
  - name: shop

keys:
  - name: shop-2026
    consumer: shop
    sha256: 4c9c103750da7864e8841dded84364f347c3d247a4dd2c91398edcc980dbfd82 # replace it

plugins:
  - name: clients
    plugin: key-auth
    service: orders
```

`soaigctl key` generates a key and its hash. Only the hash goes in the configuration: the gateway cannot show a key again. Clients send theirs in `X-API-Key`. Every option is in [`schema.json`](schema.json).

## Where the key is

- `header_names` replaces the default header. The plugin reads the first one that the request has, and does not try the next one when its key is wrong.
- In `Authorization`, `Bearer <key>` and the key alone are both accepted.
- `query_names` is empty by default, because addresses end up in logs and in the history of browsers.
- The service does not receive the key, unless you set `hide_credentials: false`. [`fluent-bit`](../fluent-bit) hides it in both cases.

## What is refused

A request without key, or with one that is unknown, expired or of another workspace, gets a 401 `unauthorized`. Add [`acl`](../acl) to choose which consumers may use a route.
