# 0060. Protect APIs and web applications with a plugin `oidc`

## Context

`jwt` checks the signed tokens of a provider, once somebody has written the address of its keys. Three things are missing: the settings read from the address of the provider, the sign-in of people in front of a web application, and the check of opaque tokens.

[ADR 0010](0010-openid-connect.md) is about something else: the people who sign in to the portal, through the control plane.

## Decision

- The plugin is apart. `jwt` stays small, and a gateway without `oidc` pays nothing for it.
- The check of a signed token must not exist twice. It leaves `jwt` for the SDK, as `soaig.tokens`, with the memory of the documents that other servers publish, `soaig.documents`.
- `audiences` turns the tokens on, and `redirect_uri` turns the sign-in on. One of them is required. In front of a web application alone, no token is accepted: otherwise, any application of the company could enter with the token that a person gave it.
- People sign in with the authorization code flow, PKCE, a nonce and a password of the application.
- The session is a cookie, encrypted with AES-256-GCM and a key derived from this password. The gateways share the password already: they need neither Redis nor a new secret. The cookie names the application and the options that made it, so it is worth nothing elsewhere or after a change of them.
- The session holds the few claims that the options use, and no token of the provider. A cookie has 4 KB, and an access token alone often takes 1 or 2.
- There is no refresh token. After `session_ttl`, the browser goes through the provider again, which answers without a question while its own session is open. This also checks that the person still has access.
- What must be remembered during the sign-in travels in `state`, encrypted, as in ADR 0010. A second cookie ties it to the browser: nobody can make a person enter with the account of someone else. Several tabs can sign in together.
- The public address is written in `redirect_uri`, and not taken from the request, for the reasons of [ADR 0015](0015-oauth-protected-resource.md).
- Only the opening of a page leads to the provider. A script receives a 401, which it can understand.
- Introspection is only for the tokens that the gateway cannot read. Asking the provider for each token would make it part of every request.

## Consequences

- `jwt` needs the version of Soaig that has `soaig.tokens`.
- Nobody can close one session from the gateway. Changing the password closes them all.
- A provider that puts no audience in its tokens does not work with `audiences`: `jwt` accepts them.
- The service cannot call another API in the name of the person, because it does not receive their access token.
- A new claim in the options makes everyone go through the provider again.
