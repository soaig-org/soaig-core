# fluent-bit

Sends each request and its response, with the headers and bodies that you choose, to the [HTTP input](https://docs.fluentbit.io/manual/data-pipeline/inputs/http) of Fluent Bit. For an entry without headers and bodies, use [`http-log`](../http-log).

```yaml
plugins:
  - name: exchanges
    plugin: fluent-bit
    config:
      url: http://fluent-bit:9880/soaig # the path becomes the tag
```

On the side of Fluent Bit:

```yaml
pipeline:
  inputs:
    - name: http
      port: 9880
  outputs:
    - name: stdout
      match: soaig
```

Every option is in [`schema.json`](schema.json).

## What an entry holds

```json
{
  "started_at": 1767225600.123, "duration": 0.012, "request_id": "…", "client": "192.0.2.1",
  "method": "POST", "host": "api.example.com", "path": "/orders", "status": 201,
  "bytes_received": 214, "bytes_sent": 187,
  "workspace": "default", "route": "orders", "service": "orders", "consumer": "shop",
  "upstream": "10.0.0.2:8080", "upstream_duration": 0.009,
  "request": {
    "headers": { "content-type": "application/json", "authorization": "[hidden]" },
    "query": { "page": "2" },
    "body": "{\"item\":7}"
  },
  "response": { "headers": { "content-type": "application/json" }, "body": "{\"id\":42}" }
}
```

The first fields are the summary of the request: they are always there. `include` chooses the rest, and sends everything by default:

| Value | Field |
| --- | --- |
| `request_headers` | `request.headers` |
| `query_parameters` | `request.query` |
| `request_body` | `request.body` |
| `response_headers` | `response.headers` |
| `response_body` | `response.body` |

For the headers only:

```yaml
include: [request_headers, response_headers]
```

What is not chosen is not read, and costs nothing. An empty list sends the summary alone.

- The request is the one that the other plugins have left: a key that `key-auth` removed is not there.
- A body longer than `max_body_bytes` is cut, and `body_truncated` is true.
- A body that is not UTF-8 text, for instance a compressed one, is in base64, and `body_encoding` says so.
- Some bodies are missing: the one of a request that the gateway answers itself, for instance to refuse a wrong key or a body that is too large, and the one of an error that nginx answers itself, such as a 502.

## Personal data

The values of the headers and query parameters that usually hold secrets are hidden. So are the ones where [`key-auth`](../key-auth) finds a key and where [`upstream-auth`](../upstream-auth) puts the secret of a service, whatever their name. Add yours with `hide`. **Bodies are sent as they are**, with the passwords and personal data they hold. On a route that receives some, leave `request_body` and `response_body` out of `include`, or remove the fields in Fluent Bit.

## Effect on the traffic

Entries leave in batches, after the response: as soon as a batch is full, or after `flush_interval`. Streams still flow as they arrive. When Fluent Bit is slow or down, each worker keeps up to 10,000 entries or 32 MB for each configuration of the plugin, for five minutes, and sends them when it is back. The plugins that send logs or traces share twice that, former configurations included. What does not fit, or waits longer, is dropped and counted in `soaig_queue_dropped_total`. So is what Fluent Bit refuses three times, with a status such as 400. While a request runs, it uses up to twice `max_body_bytes` of memory to keep the start of both bodies, or once when `include` has only one.
