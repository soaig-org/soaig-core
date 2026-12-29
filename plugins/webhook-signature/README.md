# webhook-signature

Checks that a webhook comes from GitHub, Stripe or Slack, before the service receives it. Anyone can call the address of a webhook: only the provider can sign the body with the secret that it shares with you.

```yaml
services:
  - name: deployments
    host: deployments.internal
    port: 8080

routes:
  - name: github
    service: deployments
    paths: [/webhooks/github]
    methods: [POST]

plugins:
  - name: from-github
    plugin: webhook-signature
    route: github
    config:
      provider: github
      secret: github-webhook
```

The secret is in a file of the gateway, `SOAIG_SECRETS_DIR/<workspace>/github-webhook`. Replace the file to change the secret: the gateway reads it again within 10 seconds. Neither the control plane nor the portal ever sees it.

Use one route for each provider. Every option is in [`schema.json`](schema.json).

## Providers

| `provider` | Header that is checked | Where to find the secret |
| --- | --- | --- |
| `github` | `X-Hub-Signature-256` | The field **Secret** of the webhook, that you choose |
| `stripe` | `Stripe-Signature` | The signing secret of the endpoint, with its `whsec_` |
| `slack` | `X-Slack-Signature` and `X-Slack-Request-Timestamp` | The **Signing Secret** of the application |

Stripe and Slack also sign the time. The plugin refuses their webhooks 5 minutes after the signature, or `max_age` seconds, so that nobody can record one and send it again later. The clock of the gateway must be right.

When you roll the secret of Stripe and keep the old one for a while, Stripe signs with both: the webhooks pass before and after you replace the file.

## What is refused

| Request | Answer |
| --- | --- |
| No signature, a wrong one, or one that is too old | 401 `unauthorized` |
| A body over the limit of the service | 413 `request_too_large` |
| The gateway does not have the secret | 503 `webhook_secret_unavailable` |

The service receives the body and the headers as they were sent, so it can check the signature again.

## Limits

- GitHub does not sign the time: who records a webhook can send it again. The service can remember the identifiers in `X-GitHub-Delivery`, but GitHub does not sign them either.
- The providers do not sign the path, the query nor the other headers, such as `X-GitHub-Event`. Do not give the same secret to two webhooks that must not be mixed up.
- A webhook has no consumer. The limits of `rate-limiting` count it by address.
- The old signature of GitHub, `X-Hub-Signature`, uses SHA-1 and is not read.
