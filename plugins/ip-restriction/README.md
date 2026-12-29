# ip-restriction

Allows or refuses clients according to their IP address, before the authentication.

```yaml
plugins:
  - name: office-only
    plugin: ip-restriction
    service: back-office
    config:
      allow: [192.0.2.0/24, "2001:db8:12::/48"]
```

Every option is in [`schema.json`](schema.json).

## The rules

- `allow` only lets these addresses pass. `deny` refuses its addresses, and wins over `allow`.
- An IPv4 address written in IPv6, such as `::ffff:192.0.2.7`, is the IPv4 address.
- A refused request gets a 403 `forbidden`.
- A list with an invalid address refuses the whole configuration: the gateway keeps the previous one.

**Behind a load balancer, set `SOAIG_TRUSTED_PROXIES`.** Without it, every client has the address of the load balancer.

An address is a weak proof of identity: many people may share one. Add [`key-auth`](../key-auth) or [`jwt`](../jwt) to know who calls.
