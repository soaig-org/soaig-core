# compression

Compresses the answers on their way to the clients, with Zstandard, Brotli or gzip. A JSON document often becomes 5 to 20 times smaller, and arrives sooner on a slow network.

This plugin is not in the image of the gateway, which stays small for those who do not need it. An administrator installs it from the page Marketplace of the portal. Its package brings the libraries of Brotli and Zstandard. A gateway whose volume `/var/lib/soaig` is mounted with `noexec` cannot load them, and refuses a configuration that uses this plugin.

```yaml
plugins:
  - name: catalog-compression
    plugin: compression
    service: catalog
```

The client says in `Accept-Encoding` what it can read. Among these encodings, the gateway takes the one that the client prefers, then the first one of your list. To choose yourself:

```yaml
    config:
      encodings: [br, gzip]
      level: small
```

Every option is in [`schema.json`](schema.json).

## Which encoding, which level

What three JSON documents become, and the processor time that each takes, on one core of a development machine:

| | 2 KB | 32 KB | 723 KB | Memory for each answer in progress |
| --- | --- | --- | --- | --- |
| `zstd`, `fast` | 492 bytes, 0.04 ms | 2.9 KB, 0.08 ms | 41 KB, 0.7 ms | 0.3 MB |
| `zstd`, `balanced` | 492 bytes, 0.05 ms | 2.9 KB, 0.11 ms | 41 KB, 0.8 ms | 0.5 MB |
| `zstd`, `small` | 481 bytes, 0.07 ms | 2.7 KB, 0.5 ms | 36 KB, 3.0 ms | 2.8 MB |
| `br`, `fast` | 525 bytes, 0.02 ms | 4.9 KB, 0.13 ms | 121 KB, 3.3 ms | 0.1 MB |
| `br`, `balanced` | 469 bytes, 0.15 ms | 2.7 KB, 0.26 ms | 37 KB, 3.3 ms | 0.8 MB |
| `br`, `small` | 453 bytes, 0.38 ms | 2.5 KB, 0.8 ms | 35 KB, 5.9 ms | 1.6 MB |
| `gzip`, `fast` | 531 bytes, 0.05 ms | 3.8 KB, 0.14 ms | 71 KB, 3.3 ms | 0.2 MB |
| `gzip`, `balanced` | 508 bytes, 0.05 ms | 3.1 KB, 0.25 ms | 49 KB, 5.4 ms | 0.2 MB |
| `gzip`, `small` | 492 bytes, 0.05 ms | 2.9 KB, 0.4 ms | 45 KB, 8.3 ms | 0.2 MB |

This time only counts the compression, and changes with the processor and with the answers. In the gateway, count what surrounds it too. On the same machine, with a single worker, answers of 32 KB and the level `balanced`:

| | Answers per second | More time for each answer |
| --- | --- | --- |
| Without the plugin | 20,800 | |
| `zstd` | 4,800 | 0.16 ms |
| `gzip` | 2,560 | 0.34 ms |
| `br` | 2,270 | 0.39 ms |

Multiply this extra time by the number of compressed answers per second to know what you need: 1,000 answers per second with `zstd` take 0.16 core more.

This time is taken from the other requests. On a fast network between your own services, leave the plugin out.

## What is compressed

The answers 200 to 203 whose type is in `types`: by default JSON, XML, HTML, CSS, JavaScript, CSV and plain text. These ones go through unchanged:

- an answer that the service already compressed. To let the gateway do it instead, remove `Accept-Encoding` from the requests with [`request-transformer`](../../../plugins/request-transformer): the plugin still knows what the client accepts;
- an answer smaller than `min_bytes`, 1024 by default;
- a part of an answer (206), an error, an answer to `HEAD`;
- an answer with `Cache-Control: no-transform`, or with a digest of its bytes (`Content-Digest`, `Digest`, `Content-MD5`);
- a call of gRPC, which has its own compression.

A stream of events is not in `types` by default. Add `text/event-stream` to compress it: each event still leaves at once. Each open stream then keeps the memory of the table above. When the service sends an answer without its length, its parts leave at once too, and the result is about 5% larger.

## What changes for the client

- `Content-Encoding` names the encoding, and `Content-Length` disappears.
- `Vary: Accept-Encoding` tells the caches that another client may receive something else.
- `ETag` becomes weak, with `W/` in front. A client that sends it back in `If-None-Match` still gets a 304 when the service compares it as HTTP asks.

## Secrets and compression

The size of a compressed answer can reveal a secret that it holds, even over HTTPS, when the same answer repeats a text of the request: another site makes the browser of a user send many requests, and watches the sizes. This is the attack [BREACH](https://www.breachattack.com/).

It needs a browser that adds the rights of its user by itself. So the plugin does not compress the answers to the requests with a cookie or with `Authorization: Basic`. The clients with a key or a token are not concerned.

A website whose visitors all have cookies then gains nothing. When no answer holds both a secret and a text of the request, turn on `with_cookies`. If your users are known by the certificate of their browser or by their address, the plugin cannot see it: put it only on the routes without secret.

## With the other plugins

This plugin comes last. The others see the answer as the service wrote it, and [`response-cache`](../../../plugins/response-cache) keeps it that way: each client then receives the encoding that it accepts, compressed again each time. Do not give this plugin a higher priority than the ones that read the answers.
