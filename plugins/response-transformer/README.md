# response-transformer

Changes the headers of the responses. Use it to hide what a server says about itself, or to add a security header to every answer.

```yaml
plugins:
  - name: safe-headers
    plugin: response-transformer
    service: orders
    config:
      headers:
        remove: [X-Powered-By]
        set: { X-Content-Type-Options: nosniff }
```

Every option is in [`schema.json`](schema.json).

- `remove` comes first, then `set`, which replaces a value.
- The values are fixed: they cannot come from the response.
- The answers of the gateway itself on this route, such as a 401, are changed too.
- To change a JSON body, use [`data-mapper`](../data-mapper).
