# 0030. Keep the answers of the services in the memory of the gateway

## Context

Many answers are the same for a while: a catalog, a list of countries, a setting. Asking the service each time costs it work and makes the client wait. nginx has a cache, `proxy_cache`, but it does not fit the way Soaig is configured:

- The lifetime of what a service does not date is written in the configuration file of nginx, which refuses a variable there. A plugin could not set it by route.
- It only keeps an answer that nginx buffers, and the gateway relays streams as they arrive. A cached route would need a location of its own, where streams wait.
- It comes after the choice of the target. When no target is reachable, the gateway refuses the request before nginx looks at its cache.
- Its files need a disk, and the free version has no command to forget them.

The danger of a cache in front of an API is to give a client the answer of another.

## Decision

- The plugin `response-cache` keeps the answers in a dictionary that the workers of a gateway share. `SOAIG_CACHE_SIZE` bounds it. The system gives this memory page by page, as answers arrive: a gateway that does not use the plugin pays almost nothing. Once full, it forgets what was not used for the longest time.
- The answer is noted before the plugins change it, and takes the place of the service when it is served. The other plugins then work as usual: quotas count, CORS answers for the right origin, a tool of `mcp` gets its result.
- The plugin runs after the ones that authenticate, refuse, count or change the request. A key that was revoked gets nothing from the cache.
- By default the answers of each client are apart, by consumer and by headers `Authorization` and `Cookie`. An operator who knows that a service answers everyone the same turns this off.
- The service has the last word: `Cache-Control`, `Expires`, `Vary` and `Set-Cookie` are respected as RFC 9111 asks of a shared cache. The operator chooses the lifetime of the answers that say nothing. This option has no default, because only the operator knows.
- A successful POST, PUT, PATCH or DELETE forgets the answers of its address.
- To forget everything, raise the number `generation` of the plugin. It follows the way of any other change: every gateway applies it, and the audit log keeps who did it. No new command, in the protocol nor in the Admin API.
- Everything about caching is in the plugin. The gateway only gained three functions for every plugin: a shared memory (`soaig.cache`), the answer of the service before the plugins change it (`soaig.response.observe`), and an answer sent in place of the service (`soaig.response.replay`).

## Consequences

- Each gateway has its own cache. A change that goes through one gateway leaves the others with the old answer until it expires. A cache shared in Valkey would make each request wait for the network, and the gateway depend on it.
- A restart empties the cache. A new configuration does not.
- When an answer expires, all the requests that arrive before the new one go to the service.
- The directives of the client, such as `Cache-Control: no-cache`, are ignored: RFC 9111 allows it, and anyone could otherwise go around the cache.
- An answer is copied from the shared memory for each request that receives it. The plugin keeps answers of 1 MiB by default, 10 MiB at most.
- The answers served from the cache do not count in the activity of the service: it did not answer.
