# oidc

Protects APIs and web applications with an OpenID Connect provider, such as Keycloak, Microsoft Entra ID, Okta or Auth0. The gateway reads the settings of the provider from its address.

Two uses, alone or together:

- **An API.** The applications obtain a token from the provider and send it. The gateway checks it.
- **A web application.** The gateway sends people to the sign-in page of the provider, then keeps their session. The application has nothing to do.

Every option is in [`schema.json`](schema.json).

## Protect an API

```yaml
plugins:
  - name: company
    plugin: oidc
    service: orders
    config:
      issuer: https://id.example.com/realms/main
      audiences: [orders]
```

A request needs `Authorization: Bearer <token>`. The gateway checks the signature with the keys of the provider, the dates, the issuer and the audience. `audiences` is required to accept tokens: without it, a token that any other application received would open this API. In Keycloak, add an "Audience" mapper to write this value in the tokens.

By default, the claim `sub` must be the `custom_id` of a [consumer](../../README.md). To accept everyone that the provider accepts for this API, set `consumer_required: false`.

Some providers give tokens that only they can read. `introspection: true` asks the provider about these, with `client_id` and `secret`, and keeps each answer for a minute. A token that somebody revokes may then work for one more minute. The gateway always reads signed tokens by itself. Keycloak only answers when `client_id` is one of the audiences of the token.

## Sign people in

```yaml
plugins:
  - name: company
    plugin: oidc
    service: back-office
    config:
      issuer: https://id.example.com/realms/main
      client_id: back-office
      secret: sso
      redirect_uri: https://app.example.com/oidc/callback
      logout_path: /oidc/logout
      consumer_required: false
      required_claims: { groups: [finance] }
      claim_headers: { X-User-Email: email }
```

1. At the provider, create an application with a password and the code flow, and register `redirect_uri`.
2. Put its password in a file of the gateway, `SOAIG_SECRETS_DIR/<workspace>/sso`.
3. Check that a route with this plugin receives both paths, `/oidc/callback` and `/oidc/logout`. The gateway answers them, and the application never sees them.

`redirect_uri` turns the sign-in on. Someone who opens a page without a session goes to the provider, then comes back to this page. A script that asks for data receives a 401 instead: the application can then load the page again.

A link to `logout_path` closes the session, then leads to the page of the provider that closes the one there.

## Who enters, and what the service knows

- `required_claims` keeps the people and the applications whose claims hold one of the values. All the claims that it lists are needed.
- `claim_headers` gives claims to the service in headers. A list becomes a text with commas. The gateway removes these headers from what the client sends, so the service can trust them, as long as nobody reaches it without the gateway.
- A dot leads into a claim: `realm_access.roles` finds the roles of a realm of Keycloak.
- When the identity token lacks a claim that these options use, the gateway asks the address `userinfo` of the provider.
- The service also receives the name of the consumer when there is one, as with any other key.

## Sessions

- The session is in an encrypted cookie. The gateways store nothing and need no Redis: any gateway with the same secret reads it.
- It ends after `session_ttl`, 8 hours by default. The person then goes through the provider again, often without seeing it. Someone who leaves the company keeps an open session until then.
- Signing out removes the cookie from the browser. A copy of it stays valid until its end.
- To close every session at once, change the password of the application at the provider, then in the file.
- The cookie only holds the claims that the options use. More than about 4,000 bytes do not fit: with `claim_headers`, do not send a very long list of groups.
- The cookie never reaches the service. Other sites cannot send forms with it (`SameSite=Lax`), but the other subdomains of your domain are not other sites: an application that changes data still needs its own protection.

## Limits

- One `redirect_uri` for each plugin: an application on several hosts needs a route and a plugin for each.
- `issuer` must be exactly the name that the provider gives itself, or the gateway answers 503 and writes the right one in its logs. The addresses of Microsoft for several organizations, such as `common`, do not have a fixed one and do not work.
- With `consumer_required: false`, a person has no consumer. [`rate-limiting`](../rate-limiting), [`token-budget`](../token-budget) and [`llm-cache`](../llm-cache) then use the IP address: everyone behind the address of a company shares the same quota, the same budget and the same kept answers. Give each person a consumer to tell them apart.
- When the provider is down, open sessions and known keys go on. New sign-ins get a 503.
- The service does not receive the access token of the people who sign in, only their claims.
- `secret` is required to sign people in. Client certificates and signed assertions are not supported.
- With gRPC, only tokens work.
- The tests run against a false provider. The plugin was also tried with Keycloak 26.8, and with no other provider yet.
- The applications that find the provider by themselves, such as ChatGPT and Claude, need the option `resource` of [`jwt`](../jwt).

## oidc or jwt

[`jwt`](../jwt) checks signed tokens, and nothing else. Use it when the issuer is not an OpenID Connect provider, or when its tokens name no audience. Do not put both on the same route.
