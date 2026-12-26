# response-cache

Keeps the answers of a service in memory and gives them again for a while. The service works less, and the clients wait less.

```yaml
plugins:
  - name: catalog-cache
    plugin: response-cache
    service: catalog
    config:
      ttl: 60
```

The header `Cache-Status` tells what happened to a request:

| `Cache-Status` | Meaning |
| --- | --- |
| `Soaig; hit` | The answer comes from the cache. `Age` tells how old it is, in seconds |
| `Soaig; fwd=miss; stored` | The service answered, and the answer can be kept |
| `Soaig; fwd=miss` | The service answered, and the answer is not kept |
| None | The cache does not deal with this request |

Every option is in [`schema.json`](schema.json).

## What is kept

The answers 200, 301 and 308 to a GET without body. Two ways to say for how long:

| Configuration | Duration |
| --- | --- |
| `ttl: 60` | The one that the service gives in `Cache-Control` (`s-maxage`, then `max-age`) or in `Expires`. When it says nothing, 60 seconds. An answer with `no-cache` is not kept |
| `ttl: 60`, `force_ttl: true` | Always 60 seconds, whatever duration the service gives, `no-cache` included |

With `ttl: 0`, only the answers with a duration from the service are kept, and none with `force_ttl`.

`force_ttl` only decides for the gateway: the client still receives the `Cache-Control` of the service. A new duration is for the next answers. To drop the ones already kept, raise `generation`.

Never kept, even with `force_ttl`:

- an answer with `Cache-Control: no-store` or `private`, or with `Set-Cookie`;
- an answer with `Vary: *`, or that varies with a header that the gateway writes, such as `X-Consumer-Name`;
- a stream of events (`text/event-stream`);
- an answer larger than `max_bytes`, 1 MiB by default, or cut before its end.

## Who receives an answer

Two requests share an answer when they have the same route, scheme, host, path and query, and the same value of every header that the service lists in `Vary`. By default, they must also come from the same client: the same consumer, with the same groups, and the same headers `Authorization` and `Cookie`. A token that `jwt` or `oidc` hides from the service still counts, and so does a session of `oidc`.

- When the service gives everyone the same answers, `per_client: false` shares them between all the clients. They still need their key: the cache comes after the authentication and the quotas.
- When another header changes the answer and the service does not say it in `Vary`, list it in `vary_headers`. This matters for a service that checks a key by itself, in a header such as `X-API-Key`: without it, a client could receive the answer of another.

## Forget

- A POST, PUT, PATCH or DELETE that the service accepts forgets the answers of the same address, for every client, on the gateway that it went through. It must use the same route. A list that contains the changed object stays: give it a short `ttl`.
- To forget everything, on every gateway, raise `generation` by one, in the portal or in your file.

## Memory

All the plugins of a gateway share the memory of `SOAIG_CACHE_SIZE`, `64m` by default. The memory is only taken as answers arrive. Once it is full, the answers that were not used for the longest time leave first. Each gateway has its own cache, which a restart empties.

The metric `soaig_cache_requests_total` counts the requests by route and by result, `hit` or `miss`. The logs have the same word in their field `cache`.

## Limits

- Nothing is shared between gateways.
- When an answer expires, all the requests that arrive before the new one go to the service.
- A client cannot ask to go around the cache: its `Cache-Control` is ignored.
- Answers to a POST are not kept. For the ones of models, see [`llm-cache`](../llm-cache).
- gRPC is not supported.
