# prometheus

Exposes the metrics of the requests to Prometheus.

```yaml
plugins:
  - name: metrics
    plugin: prometheus
```

Prometheus reads them at `/metrics`, on the status port of the gateway, 8100 by default. This port has no authentication: do not open it to the internet. Every option is in [`schema.json`](schema.json).

| Metric | What it measures |
| --- | --- |
| `soaig_http_requests_total` | Requests, by status |
| `soaig_http_request_duration_seconds` | Total time to serve a request |
| `soaig_http_upstream_duration_seconds` | Time spent waiting for the service |
| `soaig_http_fallbacks_total` | Failures of a service that another one replaced, by status |
| `soaig_llm_tokens_total` | Tokens, by model and type |
| `soaig_llm_first_chunk_seconds` | Time before the first part of the stream of a model |

Each one has the labels `workspace`, `service` and `route`.

`per_consumer` adds the label `consumer`. Each consumer then creates new series: avoid it with thousands of them.
