# mcp

Offers the operations of an API as tools for AI agents, with the Model Context Protocol (MCP). The service does not change: a call becomes the REST request that it stands for.

```yaml
plugins:
  - name: orders-key
    plugin: key-auth
    service: orders
  - name: orders-tools
    plugin: mcp
    service: orders
    config:
      tools: # the portal and `soaigctl tools` write them from an OpenAPI document
        - name: get_order
          description: Reads an order from its number.
          path: "/orders/{id}"
          input_schema:
            type: object
            required: [id]
            properties:
              id: { type: integer }
```

Agents connect to `/mcp`, after the path of the route. Every option is in [`schema.json`](schema.json).

**Add an authentication**, such as [`key-auth`](../key-auth) or [`jwt`](../jwt). Without it, the tools are open to every agent that reaches the gateway.

## What an agent can do

- It sees the enabled tools whose request the route serves. To give each consumer its own tools, add [`tool-acl`](../tool-acl).
- The plugins that run on the route apply to a call as to any other request: rights, quotas, logs.
- An argument that is not in the tool is refused. An argument in a path cannot lead to another operation.
- The page of another website cannot connect, unless it is in `allowed_origins`.

The answer of the service becomes the text of the result. An error of the service too, so that the model can correct its call. `view: data` shows JSON as a table in the applications that support MCP Apps.

## Metrics

`soaig_mcp_tool_calls_total` counts the calls by `workspace`, `route`, `tool` and `result`.

## Limits

- A message has 1 MB at most, and an answer `max_response_size`.
- The gateway does not check the types of the arguments: the service does, or [`request-validator`](../request-validator).
- The answer of the service must be text, such as JSON. Images and files are not passed on.
- What the service answers is read by a model: it may hold instructions written by someone else.
