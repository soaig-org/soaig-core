# secret-mask

Masks the email addresses, keys and card numbers of a request before a model receives them. The provider reads `[EMAIL_1]` where the client wrote an address.

```yaml
plugins:
  - name: openai
    plugin: llm-proxy
    service: openai
    config: { format: openai, secret: openai }
  - name: openai-mask
    plugin: secret-mask
    service: openai
```

| Sent by the client | Received by the model |
| --- | --- |
| `Refund bob@example.com on 4111 1111 1111 1111` | `Refund [EMAIL_1] on [CARD_1]` |

A value has the same name each time it comes back in a request, so the model can tell two people apart. Every option is in [`schema.json`](schema.json).

## What is masked

| Type | Values |
| --- | --- |
| `email` | Email addresses, but not `git@`, which names a server |
| `card` | Numbers of 14 to 19 digits that start like those of a payment card and whose last digit is right, in one block or in groups |
| `key` | Private keys, JSON Web Tokens, the name and password of a URL such as `postgres://user:password@host`, and the keys of OpenAI, Anthropic, AWS, GitHub, GitLab, Google, Slack, Stripe, npm, PyPI and Hugging Face |

The plugin looks everywhere in the body: the messages, the instructions, the tools, their arguments and their results. The rest of the body stays byte for byte, and a conversation that goes on keeps its beginning: the prompt cache of the provider still works.

It runs before `llm-proxy`, so the providers of `fallbacks`, the caches and the logs of `semantic-cache` only see the names too. It also works without `llm-proxy`, on any service that receives JSON.

## What is refused

The plugin never lets through what it cannot read:

| Request | Answer |
| --- | --- |
| A body that is not a JSON document, or that is compressed | 400 `bad_request` |
| A WebSocket | 400 `bad_request` |
| A body over the limit of the service | 413 `request_too_large` |

## What it tells

The logs of `http-log` and `fluent-bit` have a field `masked` with the number of different values by type, such as `{"email": 2}`, and the metric `soaig_secret_mask_values_total` counts them by route and by type. An agent sends its whole conversation at each call: a value counts again each time. The values themselves are written nowhere.

## Limits

- The answer keeps the names: the model writes "I wrote to [EMAIL_1]". An agent that needs the address to call a tool does not have it.
- A password alone, a name, a phone number or a postal address is not recognized. Neither is the secret key of AWS, which looks like any other text, nor what an image or a file in base64 shows.
- A number that is not a card can look like one. One number in ten passes the check of the last digit.
- The path, the query and the headers are not read.
- The thoughts that a model of Anthropic signed go back to it as they are: it wrote them, and refuses them when they change.
- The tests run against a false provider. No real one was tried.
