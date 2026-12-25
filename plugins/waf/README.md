# waf

Finds attacks in the requests, such as SQL injections and scripts, with the [OWASP Core Rule Set](https://coreruleset.org) and the [zentinel-modsec](https://crates.io/crates/zentinel-modsec) engine. Both are in the image of the gateway: there is nothing to install.

```yaml
plugins:
  - name: firewall
    plugin: waf
    route: orders
    config:
      mode: detect
```

Every option is in [`schema.json`](schema.json).

## Turn it on without breaking anything

1. Start with `mode: detect`. Nothing is refused.
2. Look at what it finds in the page Security of the portal: the attacks of the last 24 hours, the rules that match the most and the last suspicious requests. A button there adds the exception of the step 3. The logs of the gateway tell the same:

   ```json
   {"request_id":"7b74…","workspace":"default","route":"orders","waf":{"finding":"attack","refused":false,"score":5,"rules":[{"id":942100,"message":"SQL Injection Attack Detected via libinjection","fields":["ARGS:json.items.0.note"]}]}}
   ```

3. When a harmless request is there, add an exception with the number of the rule and the field. A rule of OWASP names the first field that it matched:

   ```yaml
   exceptions:
     - {rule: 942100, field: "ARGS:json.items.*.note"}
   ```

4. When only attacks are left, change to `mode: block`. The plugin [`ban`](../ban) can then refuse for a while the addresses that attack again and again.

The gateways keep the findings of the portal in memory, for 24 hours and until they restart, with the last 20 requests of each route. `GET /v1/findings` of the Admin API gives them. To keep them longer, the plugins `http-log` and `fluent-bit` send the same finding with the request, under `waf`. The logs and the portal hold the names of the fields, never their values. In a body that is not made of fields, such as plain text, the rules take the text for a name: its first characters may be there.

## Your own rules

The rules of OWASP come with the gateway and do not change until you update it. Add yours beside them:

```yaml
config:
  mode: block
  rules:
    - {name: backups, field: REQUEST_FILENAME, pattern: "[.](bak|sql|env)$"}
    - {name: scanner, field: "REQUEST_HEADERS:user-agent", pattern: "(?i)sqlmap|nikto"}
    - {name: links, field: "ARGS:json.items.*.note", pattern: "https?://", score: 3}
```

A rule can also have several `conditions`, all of which have to be true. This one keeps the pages of the administrators for the office, and the next one asks for a header on each write:

```yaml
  rules:
    - name: admin-outside-the-office
      conditions:
        - {field: REQUEST_FILENAME, operator: starts_with, values: [/admin]}
        - {field: CLIENT_IP, operator: in_range, values: [10.0.0.0/8], not: true}
    - name: write-without-token
      conditions:
        - {field: REQUEST_METHOD, operator: equals, values: [POST, PUT, DELETE]}
        - {field: "REQUEST_HEADERS:x-csrf-token", operator: matches, values: ["."], not: true}
```

One of the `values` is enough. For "or" between two fields, write two rules. `not: true` is true when no value is found, and so when the field is absent.

| Operator | The field |
| --- | --- |
| `equals`, `contains`, `starts_with`, `ends_with` | Is, holds, starts or ends with the text. Capital letters count |
| `matches` | Holds the pattern, a single one. Start it with `(?i)` to ignore the case |
| `in_range` | Only for `CLIENT_IP`: is one of the addresses, such as `192.0.2.7` or `10.0.0.0/8` |

A rule adds its `score` when its `pattern` is in the `field`, or when its `conditions` are true. The request is an attack when the total, with the rules of OWASP, reaches the `threshold`. Both are 5 by default: one match is enough. The logs give the `name` of the rule.

| Field | What it holds |
| --- | --- |
| `ARGS` | Every parameter of the URL and of the body. `ARGS:comment` is one of them, and the ones of a JSON body start with `json.` |
| `REQUEST_FILENAME` | The path that the gateway used to choose the route, decoded: `%20` is a space |
| `REQUEST_URI_RAW` | The path and the query, as the client wrote them |
| `QUERY_STRING` | What follows the `?`, as the client wrote it |
| `REQUEST_HEADERS`, `REQUEST_COOKIES` | Every header or cookie, or one of them with `:name` |
| `XML` | The texts and the attributes of an XML body |
| `REQUEST_METHOD`, `CLIENT_IP` | The method, and the address of the client. Only in `conditions` |

The others are in the schema. `REQUEST_BODY` is empty for a JSON or XML body: use `ARGS` or `XML`. The pattern is a [regular expression of Go](https://pkg.go.dev/regexp/syntax): there is no `(?=…)`. A pattern that is not valid, or too expensive because of long repetitions such as `{0,999}`, is refused when you save it. When the rules of a route take more than a second for a request, `on_failure` applies. Start in the mode `detect`, as with the other rules.

## What a client receives

| Status | Code | Reason |
| --- | --- | --- |
| 403 | `request_blocked` | The score reached the `threshold` |
| 400 | `bad_request` | The body is not what its type says, such as JSON that does not end |
| 413 | `request_too_large` | The body is over `max_body_size`, or holds more than 1000 values. `on_large_body: pass` accepts it |
| 503 | `waf_unavailable` | The engine did not answer in `timeout`. `on_failure: pass` lets the request go |

## Common exceptions

| Requests | Exception |
| --- | --- |
| Other content types than JSON, XML and forms, such as `application/pdf` | `{rule: 920420}` |
| OData, with parameters such as `$filter` | `{rule: 942290, field: "ARGS_NAMES"}` |
| Addresses given by their IP, such as `http://10.0.0.1/` | `{rule: 931100}`, with the field |
| Compressed bodies, which the rules cannot read | `{rule: 920450}` |

## Metrics

`soaig_waf_requests_total` counts the requests by `finding` (`none`, `attack`, `unreadable`, `incomplete` or `failed`) and tells if they were `refused`. `soaig_waf_duration_seconds` is the time that the plugin adds.

## Limits

- The rules read some places less than others. Attacks may pass in the attributes of an XML document, which a rule of your own can read, in the content of an uploaded file, and in a JSON body that is announced as a form.
- An inspection costs processor time, and much more for a large body. When too many arrive, the engine refuses the ones that waited for half of the `timeout`, and `on_failure` applies. The routes with this plugin share the engine, across all the workspaces: put `rate-limiting` on them, and lower `max_body_size` to what they need. If you raise it, raise `timeout` too: a body of 1 MiB takes a few hundred milliseconds of a processor, and more with expensive rules of your own.
- Routes with the same exceptions share their compiled rules. The engine keeps 32 different lists of exceptions: with more of them in use, it compiles them again and again and becomes slow.
- Update the gateways before you write `conditions`: with the plugin before 0.3.0, a route whose rules have some is no longer inspected, and `on_failure` applies.
- The messages of a WebSocket connection are not inspected, only the request that opens it.
- The answers of your services are not inspected.
- The plugin runs after the authentication and the quotas, and before the plugins that change the request.
- Messages for a language model often speak of code and commands, which look like attacks. Leave these routes out.
- A WAF stops known kinds of attacks. It does not replace the checks of your services.
