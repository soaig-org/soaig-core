# correlation-id

Gives every request an identifier, for the service and for the client. The same one in all the logs lets you follow a request from one service to the next.

```yaml
plugins:
  - name: request-id
    plugin: correlation-id
```

The identifier is in the header `X-Request-ID`, unless you set `header_name`. Every option is in [`schema.json`](schema.json).

## The identifier of the client

The plugin keeps the one that a client sends when it is well formed: 128 characters at most, among letters, digits and `-`, `_`, `.`, `:`. It replaces any other one, because what a client sends ends up in logs. When the client repeats the header, only the first value counts.

A client may choose an identifier that already exists. Set `accept_client_id: false` where this matters.
