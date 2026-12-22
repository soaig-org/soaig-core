# 0015. Lead the applications to the provider that signs people in

## Context

ChatGPT, Claude and other chat applications open a protected MCP server only by signing a person in with OAuth. They need two things from the server: a refusal that leads to a document, and this document, which names the provider that issues the tokens (RFC 9728).

The plugin `jwt` already checks the tokens of a provider: signature, issuer, audience and dates.

## Decision

- Soaig is only the protected resource. It issues no token, registers no application and shows no sign-in page: the provider of the company does. It must offer the code flow with PKCE, publish its metadata, and register the applications by itself or by hand.
- The setting `resource` of `jwt` holds the public address that people connect to. With it, the plugin answers the document, and every refusal 401 leads there. The behavior without it does not change.
- This belongs to `jwt` and not to `mcp`: the document describes who may enter, and any API can use it.
- The document is under the address of the resource, `/orders/mcp/.well-known/oauth-protected-resource`. A route only receives what is under its own path, so the well-known address at the root of the host would need another route. The refusal gives the exact address, which RFC 9728 and MCP allow.
- The address is written in the configuration, and not taken from the request: the gateway may be behind other proxies, and a client must not choose what the document says.
- When `audiences` is empty, the token must be issued for `resource`. Some providers cannot do that: `audiences` then gives the value that they write.
- `scopes` are asked for, and not checked. Providers name them differently in the request and in the token. The audience, the consumer and its groups decide who enters.

## Consequences

- A protected API opens in the chat applications with one more line of configuration, when the provider allows it.
- By default, `jwt` refuses the people who match no consumer. `consumer_required: false` lets in everyone that the provider accepts for this API.
- An application that looks only at the root of the host does not find the document.
- The rights for each tool, and the questions for more scopes in the middle of a conversation, are not there.
