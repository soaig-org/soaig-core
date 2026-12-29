# request-size-limiting

Refuses the requests whose body is too large. Use it where small bodies are the rule, such as a login or a search.

```yaml
plugins:
  - name: small-orders
    plugin: request-size-limiting
    route: orders
    config:
      max_bytes: 65536
```

Every option is in [`schema.json`](schema.json).

| Request | Answer |
| --- | --- |
| A body over `max_bytes` | 413 `request_too_large` |
| A body whose size cannot be known before it is read, in HTTP/2 | 411 `length_required` |

The limit of the service, `max_body_size`, applies in any case: this plugin can only go below it.
