# acl

Allows or refuses consumers according to their groups. It needs a plugin that tells who the client is, such as [`key-auth`](../key-auth), [`jwt`](../jwt) or [`oidc`](../oidc).

```yaml
consumers:
  - name: shop
    groups: [partners]

plugins:
  - name: orders-key
    plugin: key-auth
    service: orders
  - name: partners-only
    plugin: acl
    service: orders
    config:
      allow: [partners]
```

Every option is in [`schema.json`](schema.json).

## The rules

- `allow` only lets the consumers of one of its groups pass. `deny` refuses those of one of its groups, and wins over `allow`.
- A request without consumer is refused, even with `deny` alone. This also holds for a valid token that matches no consumer.
- A refused request gets a 403 `forbidden`.

To choose the tools of an AI agent rather than the whole route, use [`tool-acl`](../tool-acl).
