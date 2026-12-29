# jwt

Identifies the consumer from a signed token, a JSON Web Token, that an identity provider issued.

```yaml
consumers:
  - name: billing
    custom_id: billing-app

plugins:
  - name: staff
    plugin: jwt
    service: orders
    config:
      issuer: https://login.example.com
      jwks_uri: https://login.example.com/keys
      audiences: [orders]
```

The client sends `Authorization: Bearer <token>`. The claim `sub` of the token, or `consumer_claim`, must be the `custom_id` of a consumer. Every option is in [`schema.json`](schema.json).

**Set `audiences`.** Without it, and without `resource`, the plugin accepts every token of the issuer, also those made for another application.

## What is checked

- The signature, with the public keys of the issuer: those of `jwks_uri`, or `public_key`. Shared secrets, such as HS256, are never accepted.
- The issuer, the audience and the dates. A token without an expiration date is refused.

| Request | Answer |
| --- | --- |
| No token, or one that is not valid | 401 `unauthorized` |
| A valid token that matches no consumer | 403 `forbidden`. With `consumer_required: false`, it passes without consumer |
| The keys of the issuer could never be read | 503 `unavailable` |

## AI applications

With `resource`, the plugin tells the applications that sign people in with OAuth where the issuer is, at `/.well-known/oauth-protected-resource` after the address of the resource. Use it with [`mcp`](../mcp).

## Limits

- A token stays valid until it expires, even when the issuer revokes it. Choose short lives.
- To sign people in to a web page, or for the tokens that only the provider can read, use [`oidc`](../oidc).
