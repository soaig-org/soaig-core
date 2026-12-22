# 0014. Show the answers of the tools with one interface that Soaig provides

## Context

MCP Apps is an extension of MCP: a tool names a web page, and the chat application opens it in a sandbox to show the answer. Its version 2026-01-26 is stable.

The APIs behind the gateway answer with JSON, which few people want to read, and most of them have no such page. Three needs exist: an interface for an API that has none, the interface that a team wrote for its API, and the interfaces of an existing MCP server.

## Decision

- Start with the first need. A tool of the plugin `mcp` with `view: data` opens a page that Soaig provides. It shows a list as a table and an object as its fields.
- The page is one file, `view.html`, without dependency. It reads the text that the model receives, so that the answer is sent once and in one format.
- The page loads nothing and sends nothing outside of the chat application, and declares it. What the API answers only becomes text, never HTML.
- The view is chosen tool by tool, and off by default: an interface at each step of an agent would be in the way.
- The tool names its view for every client. The gateway keeps no session, so it cannot remember what an older client announced. The clients without MCP Apps ignore the name and show the text.
- The address of the page, `ui://soaig/data`, never changes. Some applications keep the list of the tools until a person approves a new one: another address would break them at the next version.

## Consequences

- An API gets an interface with one line of configuration, and no code to write or to host.
- The page only shows. It neither calls a tool nor changes anything.
- An application may keep an older page for some time after an update of the gateway.
- `view` is a name and not a switch, so that the interfaces of a team can come next, with their own names.
- Sign-in with OAuth is not needed for MCP Apps. It stays needed to use a protected API from the chat applications that only sign people in that way.
