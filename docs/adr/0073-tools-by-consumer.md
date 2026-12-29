# 0073. Give each consumer its own MCP tools

## Context

With the plugin `mcp`, a tool is on or off for everyone ([0013](0013-mcp.md)). A company wants an agent that reads and another one that also writes, on the same API. `acl` only opens or closes a whole route.

## Decision

- A plugin of its own, `tool-acl`, that runs before `mcp`. Who does not need it pays nothing, and it uses the SDK of 0.10.0, so that the marketplace can offer it without a new version of Soaig.
- Rules give tools to groups or to consumers. They only add up, and what no rule gives is refused. There is no `deny`: with one, a tool added later would be open by mistake.
- The client does not see the other tools. A call to one of them gets the answer of an unknown tool.
- The route only serves the endpoint of the agents. `mcp` turns a call into a request on the same route, that a client could send itself with the same key. The rules would then only be advice.

The rules could be options of `mcp`. Its configuration, often written by the portal from an OpenAPI document, would then hold the rights too, and each new import could change them.

## Consequences

- An API that serves agents and direct clients needs two routes.
- The plugin reads each message, and `mcp` reads it again. It keeps the list of the tools in memory to filter it.
- The tools of an MCP server that already exists, behind Soaig, are not covered: nothing was tried with one.
