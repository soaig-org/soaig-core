# tool-acl

Chooses which MCP tools each consumer sees and calls. It needs [`mcp`](../mcp) on the same route or service, and a plugin that tells who the client is, such as [`key-auth`](../key-auth), [`jwt`](../jwt) or [`oidc`](../oidc).

```yaml
consumers:
  - name: support-agent
    groups: [support]
  - name: back-office

plugins:
  - name: orders-key
    plugin: key-auth
    route: orders-tools
  - name: orders-rights
    plugin: tool-acl
    route: orders-tools
    config:
      everyone: [get_status]
      rules:
        - { groups: [support], tools: ["get_*", create_order] }
        - { consumers: [back-office], tools: ["*"] }
  - name: orders-tools
    plugin: mcp
    route: orders-tools
    config:
      tools: # the portal and `soaigctl tools` write them from an OpenAPI document
        - { name: get_order, description: Reads an order., path: "/orders/{id}" }
        - { name: create_order, description: Creates an order., method: POST, path: /orders, body: order }
```

Here `support-agent` reads and creates orders, `back-office` has every tool, and any other client only `get_status`. Every option is in [`schema.json`](schema.json).

## The rules

- A consumer has the tools of all the rules that name it or one of its groups, and the ones of `everyone`. A tool that no rule gives is refused: a new tool stays closed until you open it.
- A `*` only stands at the end of a name.
- `tools/list` only shows the tools of the client. A call to another one gets the answer of a tool that does not exist, so a client cannot learn its name. The plugins that write logs, such as [`http-log`](../http-log), tell it in `refused_tool`.
- A tool that is not `enabled` in `mcp` stays closed for everyone.

## The other requests

A tool is a request to the API. A client that sends this request itself, with the same key, would go around the rules. So a route with this plugin only serves the endpoint of the agents, and refuses everything else with a 403. For the clients that call the API directly, add another route to the same service, and choose who may use it with [`acl`](../acl).

If you change `path` in `mcp`, change it here too. Otherwise, the agents are refused.

Keep the priority of this plugin above the one of `mcp`, and under the ones that identify the client. This is so by default.
