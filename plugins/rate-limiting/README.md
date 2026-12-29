# rate-limiting

Limits the number of requests per second, minute, hour or day. [`connection-limiting`](../connection-limiting) limits those in progress at the same time.

```yaml
plugins:
  - name: orders-quota
    plugin: rate-limiting
    service: orders
    config:
      limits:
        - { window: second, limit: 20 }
        - { window: day, limit: 10000 }
```

Every limit applies. Above one of them, the client gets a 429 `rate_limited`, with the time to wait in `Retry-After`. Every option is in [`schema.json`](schema.json).

## What is counted

- By default, the requests of each consumer. `by` chooses the address, a header or the whole route instead.
- A request without consumer, or without the header, is counted by address. An IPv6 client usually has a whole network: its /64 is counted together.
- The routes where the same plugin runs share the count. A refused request does not count.
- The windows slide: a client cannot use two daily quotas around midnight. The count is an estimate, from the current window and the one before.

**Behind a load balancer, set `SOAIG_TRUSTED_PROXIES`.** Without it, every client has the address of the load balancer.

A header proves nothing: a client that changes the one of `by: header` gets a new quota. Only count by a header that something before the gateway writes.

## Several gateways

Each gateway counts alone. With `shared`, they count together through the Redis of `SOAIG_REDIS_URL`, and the limit can be passed by the requests of a quarter of a second. While Redis is down, each one counts alone again.

When the memory of the counters is full, requests pass and the gateway writes an error.

## Ban the addresses that insist

With its option `refusals`, the plugin [`ban`](../ban) refuses for a while an address that passes its limit again and again. The limits of a consumer, a header or a route do not count there.
