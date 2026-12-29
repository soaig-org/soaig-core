# cors

Lets the web pages of other origins call an API from a browser, and answers the preflight requests in place of the service.

```yaml
plugins:
  - name: website
    plugin: cors
    service: orders
    config:
      origins: ["https://app.example.com"]
      credentials: true
```

Every option is in [`schema.json`](schema.json).

## What it decides

- The plugin runs before the authentication: a preflight request has no key.
- It decides alone which origins are allowed, and whether cookies are. The headers `Access-Control-Allow-Origin` and `Access-Control-Allow-Credentials` of the service are replaced.
- `*` allows every origin, without credentials.

## Limits

This plugin does not protect an API. For another origin, it leaves the headers out and the browser hides the answer from the page, but the service receives the request. Other clients than browsers ignore these headers. To refuse a client, use [`key-auth`](../key-auth) or [`jwt`](../jwt).
