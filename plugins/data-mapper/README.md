# data-mapper

Changes the JSON of the requests and of the answers, with filters in the language of [jq](https://jqlang.org/manual/). The engine is in the image of the gateway: there is nothing to install.

```yaml
plugins:
  - name: order-format
    plugin: data-mapper
    route: orders
    config:
      request:
        filter: |
          {
            id: .order.number,
            total: ([.order.items[] | .price * .quantity] | add)
          }
      response:
        filter: "{ reference: .id, state: (.status | ascii_downcase) }"
```

With this configuration, the service receives `{"id":42,"total":112.3}` when the client sends:

```json
{"order": {"number": 42, "items": [{"price": 49.9, "quantity": 2}, {"price": 12.5, "quantity": 1}]}}
```

`request` and `response` are independent: give one, or both. Every option is in [`schema.json`](schema.json).

## Try a filter

The form of the portal runs the filter on an example while you write it. The Admin API does the same:

```bash
curl -X POST http://localhost:8001/v1/filters/preview -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"filter": "{ reference: .id }", "input": "{\"id\": 42}"}'
```

The control plane refuses a configuration whose filter has a mistake, and says where it is.

## What it changes

- A request with a body. A request without one goes through.
- An answer with a body, when the service succeeds (2xx). Its errors reach the client as they are.

The `Content-Type` of the body is not looked at: what arrives must be JSON, and what leaves is `application/json`. A filter gives exactly one document. To make a list, put it between `[` and `]`.

| Situation | Status | Code |
| --- | --- | --- |
| The body of the client is not JSON | 400 | `invalid_json` |
| The body of the client does not suit the filter | 422 | `mapping_failed` |
| The body of the client is over `max_body_size` | 413 | `request_too_large` |
| The answer of the service is not JSON, or does not suit the filter | 502 | `mapping_failed` |
| The answer of the service is over `max_body_size` | 502 | `response_too_large` |
| The filter takes longer than `timeout`, or too much memory | 503 | `mapping_unavailable` |

The original document is never sent instead: a filter may be there to hide a part of it. The logs of the gateway give the reason, without any value of the document.

## Limits

- With `response`, the client waits for the whole answer: the route has no streams and no WebSocket, and the `fallbacks` of `llm-proxy` do not apply.
- A document has at most 128 levels and 1 MiB.
- Each processor of the gateway runs one filter at a time. A slow one delays the other filters, not the requests without filter.
- A filter does not read files, variables of the environment or other documents: `env`, `$ENV`, `input`, `inputs`, `debug`, `stderr`, `halt`, `import` and `include` do not exist. [`mapper/`](../../mapper/README.md) lists the other differences with jq.

The metric `soaig_data_mapper_duration_seconds` gives the time spent in the filters, by route.
