# connection-limiting

Limits the requests that one address has in progress at the same time. [`rate-limiting`](../rate-limiting) counts how many arrive, this plugin counts how many stay: a client that keeps many slow requests or streams open uses up your services without ever passing a rate.

```yaml
plugins:
  - name: connections
    plugin: connection-limiting
    config:
      connections: 100
```

Above the limit, the client gets a 429 with the code `too_many_connections`, before the authentication. Every option is in [`schema.json`](schema.json).

## What counts

- A request counts from the end of its headers to the end of its answer. A stream or a WebSocket connection counts as long as it is open.
- With HTTP/2, one connection carries several requests: each of them counts.
- A connection that has not sent its headers yet does not count. The gateway closes it after 10 seconds.
- An IPv6 client usually has a whole network. Its /64 is counted together.
- Every route where the same plugin runs shares the count.

## Before you turn it on

- **Behind a load balancer, set `SOAIG_TRUSTED_PROXIES`.** Without it, every client has the address of the load balancer. A private address, such as `10.0.0.7`, has no limit unless you set `private_addresses`, but the public address of a proxy would.
- Many people may share one address, such as those of a company or of a mobile network. Start with a high limit, or put the ones that you know in `never`.

## Ban the addresses that insist

With its option `refusals`, the plugin [`ban`](../ban) refuses for a while an address that passes this limit again and again.

## Metrics

`soaig_connections_refused_total` counts the refused requests by `workspace`.

## Limits

- Each gateway counts alone: a connection only exists on one of them.
- A stream longer than one to two hours stops counting.
- An attacker with many addresses gets this limit for each of them. An attack that fills your Internet connection must be stopped before it reaches the gateway, by your host or by a service such as Cloudflare.
