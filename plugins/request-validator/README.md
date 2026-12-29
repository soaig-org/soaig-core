# request-validator

Compares each request with the [OpenAPI 3](https://spec.openapis.org/oas/latest.html) document of the API, and refuses what the document does not describe: an unknown path or method, a wrong parameter, a wrong JSON body. The plugin `waf` looks for attacks. This one only lets through what the API expects.

```yaml
plugins:
  - name: orders-validator
    plugin: request-validator
    service: orders
    config:
      mode: block
      document:
        openapi: 3.1.0
        paths:
          /orders:
            post:
              requestBody:
                required: true
                content:
                  application/json:
                    schema:
                      type: object
                      required: [quantity]
                      additionalProperties: false
                      properties:
                        quantity: { type: integer, minimum: 1 }
```

`POST /orders` with `{"quantity": 0}` never reaches the service. The client receives:

```json
{"error": {"code": "invalid_request", "message": "body.quantity must be at least 1."}}
```

Every option is in [`schema.json`](schema.json).

## Give the document

The portal takes the document in JSON. The Admin API too, here with [jq](https://jqlang.org/):

```bash
jq '{name: "orders-validator", plugin: "request-validator", service: "orders", config: {document: .}}' openapi.json \
  | curl -X POST http://localhost:8001/v1/workspaces/default/plugins -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" -d @-
```

A YAML file can hold the document too. When the API changes, give the new one.

## Start in the mode `detect`

By default, everything passes. The logs of `http-log` and `fluent-bit` have a field `validation` for the requests that do not suit the document:

```json
{"finding": "body", "operation": "POST /orders", "place": "body.quantity", "message": "must be at least 1"}
```

It never holds a value sent by the client. Correct the document or the clients, then choose the mode `block`. The metric `soaig_request_validator_requests_total` counts the requests by route and by finding.

## Paths

Clients call the paths of the document, after `base_path`. Without this option, it is the path of the first server of the document: `/v1` for `https://api.example.com/v1`. When a route adds a prefix, give it: `/shop/v1`.

## What is refused

| Request | Finding | Answer |
| --- | --- | --- |
| A path that is not in the document | `unknown_operation` | 404 `unknown_operation` |
| A method that the path does not have | `unknown_method` | 405 `method_not_allowed` |
| A parameter that is missing or wrong, in the path, the query, the headers or the cookies | `parameter` | 400 `invalid_request` |
| A body that is missing, that is not JSON, or that does not suit its schema | `body` | 400 `invalid_request` |
| A body of a type that the operation does not take | `media_type` | 415 `unsupported_media_type` |
| A JSON body over `max_body_size` | `large_body` | 413 `request_too_large` |
| A request that needs too much work to be checked | `too_complex` | 400 `invalid_request` |
| A request that needs a part of the document that the plugin does not understand | `unchecked` | 500 `request_not_checked` |

- `on_unknown_operation: pass` lets through what is not in the document, without any check.
- `on_unknown_query: refuse` also refuses the query parameters that the document does not name.
- A JSON body that has the same field twice is refused: the service could read the other one.
- A query parameter or a cookie that is sent twice only suits a schema of type `array`, for the same reason. A body with several `Content-Type` is refused.
- `HEAD` follows the description of `GET`. Add the plugin `cors`, which answers before this one, or describe `OPTIONS`.
- With the plugin `mcp` on the same route, the calls of the tools are checked too.

## Limits

- Only JSON bodies are compared with their schema. For a form, a file or XML, only the type is checked.
- The answers of the service are not checked, nor the credentials that the document asks for: use `key-auth`, `jwt` or `oidc`.
- The references must stay inside the document: put a document in several files together first.
- Not supported: `unevaluatedProperties`, `unevaluatedItems`, `$dynamicRef`, `$recursiveRef`, and the styles `matrix` and `label`. The requests that need them are `unchecked`, and the error log of the gateway says why.
- The formats checked are `date`, `date-time`, `uuid`, `ipv4`, `ipv6` and `int32`. The others, such as `email`, are not.
- A regular expression that takes too long on a text refuses the request.
- Numbers have the precision of JavaScript, about 16 digits.
- The control plane does not read the document further than its version and its paths. The mode `detect` shows its mistakes.
