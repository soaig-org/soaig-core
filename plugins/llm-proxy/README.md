# llm-proxy

Calls an LLM provider with a key that stays in the gateway. Clients keep the SDK of the provider and change two settings: the address, and a Soaig key in place of the one of the provider.

```yaml
services:
  - name: openai
    protocol: https
    host: api.openai.com
    path: /v1
    read_timeout: 600000 # a model may think for minutes before its first byte

routes:
  - name: openai
    service: openai
    paths: [/openai]

plugins:
  - name: clients
    plugin: key-auth
    service: openai
    config:
      header_names: [Authorization, X-API-Key] # where the SDKs put their key
  - name: openai
    plugin: llm-proxy
    service: openai
    config:
      format: openai
      secret: openai
      aliases: { fast: the-name-of-a-model }
```

The key is in a file of the gateway, `SOAIG_SECRETS_DIR/<workspace>/openai`. Replace the file to change the key: the gateway reads it again within 10 seconds. In Kubernetes, mount one secret for each workspace.

```python
client = OpenAI(base_url="https://gateway.example.com/openai", api_key=SOAIG_KEY)
```

Every option is in [`schema.json`](schema.json).

## Providers

The format of the provider does not change: there is no translation from one to another.

| Provider | `format` | `host` and `path` of the service |
| --- | --- | --- |
| OpenAI | `openai` | `api.openai.com`, `/v1` |
| Anthropic | `anthropic` | `api.anthropic.com`, without `path`: its SDK adds `/v1` |
| Google Gemini | `openai` | `generativelanguage.googleapis.com`, `/v1beta/openai` |
| Mistral | `openai` | `api.mistral.ai`, `/v1`, with `stream_usage: false` |
| Azure OpenAI | `openai` | `<resource>.openai.azure.com`, `/openai/v1` |
| Ollama | `openai` | Its address with the port 11434 and the protocol `http`, `/v1`, without `secret` |
| Another server of your own that is compatible with OpenAI | `openai` | Its address, without `secret` when it has no key |

The tests run against a false provider that follows the documentation of OpenAI and Anthropic. The three calls and their streams were also tried by hand with Ollama 0.40.25. The other rows come from the documentation of each provider.

### Ollama

- Leave `stream_usage` on: without it, Ollama does not give the consumption of a stream.
- When it only listens on `127.0.0.1`, Ollama answers 403 to the names that it does not know. IP addresses, `localhost`, `host.docker.internal` and the names in `.local` pass.
- `format: anthropic`, without `path`, works too, except the count of tokens before a call.

## What passes

Only the calls whose tokens can be counted, and the ones that consume none: `/chat/completions`, `/responses`, `/embeddings`, `/messages`, the count of tokens, the list of the models, and [what is left of a token budget](../token-budget#follow-the-consumption). Anything else gets a 404, because the key of the gateway would also open the files and the batches of your account.

- A background call of Responses is refused: its consumption never comes back through the gateway.
- `models` lists the models that clients may call. A plugin on a consumer replaces the one of the service, for instance with a longer list.
- A field written twice, or `Model` in place of `model`, gets a 400: some providers would read another value than the one that the gateway checked.
- The provider does not receive the address of the client, nor the name of the consumer.

## Tokens

The consumption comes from the answer of the provider, streams included. The [`prometheus`](../prometheus) plugin counts it in `soaig_llm_tokens_total`, [`opentelemetry`](../opentelemetry) adds it to the spans, and [`http-log`](../http-log) and [`fluent-bit`](../fluent-bit) put it under `llm` in their entries. [`token-budget`](../token-budget) and [`agent-guard`](../agent-guard) set limits on it.

Chat Completions only gives the consumption of a stream when the request asks for it. The plugin asks, and removes the additional event when the client did not want it. Turn `stream_usage` off only for a service that refuses `stream_options`. Mistral does not document this field and gives the consumption without it. With a service that never gives it, the metrics count nothing for a stream, and `token-budget` keeps its estimate.

Prompts and answers are never stored. The request is changed only where it must be, so that the prompt cache of the provider still works.

## Limits

- An answer that is not a stream, or one event of a stream, is not read above 8 MB. It still reaches the client.
- WebSocket connections to a provider are not supported.
