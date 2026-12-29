# request-transformer

Changes the headers and the query of the requests that the service receives.

```yaml
plugins:
  - name: orders-version
    plugin: request-transformer
    route: orders
    config:
      headers:
        remove: [X-Debug]
        set: { X-Api-Version: "2" }
      query:
        remove: [debug]
```

Every option is in [`schema.json`](schema.json).

- `remove` comes first, then `set`, which replaces a value. `add` in `headers` keeps the values of the client and puts yours after a comma.
- The values are fixed: they cannot come from the request.
- The gateway writes some headers itself, such as `Host` and `X-Forwarded-For`. The configuration refuses them.
- To change a JSON body, use [`data-mapper`](../data-mapper).

Do not write a password or a key here: everyone who reads the configuration sees it. [`upstream-auth`](../upstream-auth) reads it from a file of the gateway.
