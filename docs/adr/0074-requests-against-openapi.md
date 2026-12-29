# 0074. Compare the requests with the OpenAPI document of the API

## Context

The WAF recognizes attacks. It does not know what an API expects: a negative quantity, an extra field `admin` or a forgotten path look harmless. Most APIs already have an OpenAPI document that says it.

## Decision

- A plugin of its own, `request-validator`. It uses the SDK of 0.10.0, so that the marketplace can offer it without a new version of Soaig.
- Its configuration holds the document itself. For `mcp`, a person chooses the tools ([0013](0013-mcp.md)). Here the document is the rule, and giving the new one is enough when the API changes.
- The schemas are compiled into Lua functions when the configuration is loaded. No library and no engine in another process: a body of 400 bytes took about 10 microseconds on a development machine, one of 900 KB about 25 milliseconds.
- What the plugin does not understand is never accepted. It does not refuse the configuration either, which would stop the changes of every workspace: only the requests that need this part are concerned.
- The client chooses the texts and the document the expressions. Each comparison and each request has a limit of work, and the worker serves other requests in between.
- `detect` is the default mode, as for `waf`: a document often forgets something.

## Consequences

- The answers of the service are not checked.
- The document goes to every gateway with its descriptions, which are of no use there.
- `unevaluatedProperties` and references to other documents are not supported.
