# opentelemetry

Sends a trace of each request to an OpenTelemetry collector.

```yaml
plugins:
  - name: traces
    plugin: opentelemetry
    config:
      endpoint: http://collector:4318/v1/traces
      sampling_ratio: 0.1
```

The gateway sends the spans in OTLP over HTTP, in JSON. Every option is in [`schema.json`](schema.json).

## What a span holds

The method, the path without its query, the status, the address of the client, the workspace, the service, the route, the consumer, the target and its duration. With [`llm-proxy`](../llm-proxy), also the model and its tokens. It never holds headers, bodies nor messages.

The service receives the header `traceparent` of W3C Trace Context, so its own spans join the same trace.

## Sampling

`sampling_ratio` chooses the share of the new traces. When a client sends a valid `traceparent`, its decision is followed: it can have all its requests recorded, or none. On a public API, remove this header before the gateway if this matters.

## Limits

- The values of `headers` are in clear in the configuration: everyone who reads it sees them.
- Spans leave in batches, after the response. When the collector is down, a bounded number of them waits, and the rest is dropped and counted in `soaig_queue_dropped_total`.
