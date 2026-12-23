# upstream-auth

Calls a service with an account that stays in the gateway: an API token, a name and a password, or an OAuth 2.0 application. Your clients keep their Soaig key, with its quotas and its logs, and never see the account.

```yaml
services:
  - name: crm
    protocol: https
    host: api.crm.example.com

routes:
  - name: crm
    service: crm
    paths: [/crm]

plugins:
  - name: clients
    plugin: key-auth
    service: crm
  - name: crm-account
    plugin: upstream-auth
    service: crm
    config:
      secret: crm
```

The token is in a file of the gateway, `SOAIG_SECRETS_DIR/<workspace>/crm`. Replace the file to change the token: the gateway reads it again within 10 seconds. In Kubernetes, mount one secret for each workspace. Neither the control plane nor the portal ever sees it.

Always put a plugin that identifies the clients on the same service. Without one, anybody who reaches the route uses your account.

Every option is in [`schema.json`](schema.json).

## What the service expects

| The service asks for | `config`, beside `secret` | Content of the file |
| --- | --- | --- |
| `Authorization: Bearer <token>` | | The token |
| `Authorization: Token <token>` | `scheme: Token` | The token |
| `Authorization: <token>` | `scheme: none` | The token |
| `X-API-Key: <token>` | `header_name: X-API-Key` | The token |
| `?api_key=<token>` | `query_name: api_key` | The token |
| A name and a password (HTTP Basic) | `username: bot@example.com` | The password |
| OAuth 2.0, `client_credentials` | `oauth2`, see below | The client secret |

Prefer a header to a query parameter: addresses end up in logs, the ones of the service and the error log of the gateway.

## OAuth 2.0

```yaml
config:
  secret: crm
  oauth2:
    token_url: https://login.crm.example.com/oauth/token
    client_id: soaig
    scopes: [contacts.read]
    parameters: { audience: "https://api.crm.example.com" } # when the server asks for it
```

The gateway obtains the access token at the first request, keeps it in memory and renews it before it expires: a minute before, or earlier for a token that lives less than ten minutes. A token that comes without a lifetime is renewed every 5 minutes.

- Some servers only read the identifier and the secret in the form: set `client_authentication: body`.
- When the server of the tokens is down, the current token stays in use until it expires. After that, clients get a 503 and the gateway tries again every 5 seconds.
- When the service answers 401, the client receives this answer, and the next request asks for another token. A token younger than 30 seconds is kept: the 401 has another reason.
- Each worker of each gateway has its own token. Count them if your provider charges for tokens or limits how many are valid together.

## What does not pass

- `Authorization` and `Cookie`, from the client to the service.
- `Set-Cookie`, from the service to the client: a session opened with your account would work without the gateway. An API that needs its cookies does not work with this plugin.
- The address of the client and the name of the consumer. For a service of your own, `hide_client: false` sends them.

## Several accounts

A plugin on a consumer replaces the one of the service: give it another `secret`, and this consumer uses another account.

With [`mcp`](../mcp) on the same route, AI agents use the service as tools. With [`llm-proxy`](../llm-proxy) without `secret`, a provider of models receives a token of OAuth.

## Limits

- Everyone who uses an account has all its rights. Limit them at the service, and choose what passes with the `paths` and the `methods` of the routes.
- No account for each person with their consent (`authorization_code`), no client certificate and no signed assertion.
- The tests run against a false service. No real SaaS was tried.
- With gRPC, use a header: `query_name` has no effect.
