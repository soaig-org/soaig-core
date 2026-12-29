# mock

Answers with a fixed response, without calling the service. Use it to work on an application before its API exists.

```yaml
plugins:
  - name: orders-mock
    plugin: mock
    route: orders
    config:
      body: '{"id": 42, "status": "shipped"}'
      delay: 200
```

Every option is in [`schema.json`](schema.json).

- It runs after the plugins that may refuse or count a request: the mocked API keeps its authentication and its quotas.
- Each route has one answer. It cannot depend on the request.
- The statuses 204, 205 and 304 accept no `body`.
