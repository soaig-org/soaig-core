# llm-proxy

Calls an LLM provider with a key that stays in the gateway. Clients keep the SDK of the provider and change two settings: the address, and a Soaig key in place of the one of the provider.

```yaml
plugins:
  - name: llm
    plugin: llm-proxy
    paths: [/llm]
    config:
      providers:
        - provider: openai
          models: { fast: a-model-of-openai }
        - provider: mistral
          models: { fast: a-model-of-mistral }
```

That is all: no service, no route. Put the key of each provider in a file of the gateway, `SOAIG_SECRETS_DIR/<workspace>/openai` and `SOAIG_SECRETS_DIR/<workspace>/mistral`, then give each client a [Soaig key](../key-auth).

```python
client = OpenAI(base_url="https://gateway.example.com/llm", api_key=SOAIG_KEY)
client = Anthropic(base_url="https://gateway.example.com/llm", api_key=SOAIG_KEY)
```

Replace a file to change a key: the gateway reads it again within 10 seconds. In Kubernetes, mount one secret for each workspace. When a file is missing or has another name, the portal and `missing_secrets` in `GET /v1/activity` say which one, and the provider is skipped.

Every option is in [`schema.json`](schema.json).

## Paths of its own

Soaig knows `openai`, `anthropic`, `mistral`, `gemini` and `ollama`. For another server, create a service and give its name as `provider`, with `secret` when it needs a key.

- **Order.** The first provider of the list that has the model answers. The next one takes over [when it fails](#when-a-provider-fails).
- **Models.** `models` gives the names that clients may use, and the model of the provider behind each. With one provider it is optional, and every model passes. With several it is required, because only you know which models replace each other. The list of the models that a client reads is then this one.
- **Formats.** One path serves the SDK of OpenAI and the one of Anthropic. A request in the format of Anthropic goes to `anthropic`, `ollama` or your own services, and is never translated.
- **Access.** Clients need a Soaig key, in `Authorization` or `X-API-Key`, without anything to write. To choose other options, add your own `key-auth` with `route: llm`, the name of the plugin. With a [`jwt`](../jwt) or an [`oidc`](../oidc) on this route or on everything, the tokens replace the keys. To leave the paths open, write that `key-auth` with `enabled: false`.
- **Other plugins.** The route has the name of the plugin: a [`token-budget`](../token-budget) or a [`rate-limiting`](../rate-limiting) goes on `route: llm`.
- **Address and timeouts.** A service of the workspace with the name of a provider replaces the one that Soaig knows. This is how to use another region, or an Ollama that is not on the computer that runs Docker, `host.docker.internal:11434`.
- **Turned off,** the plugin answers 503 on its paths. Deleted, nothing remains.

`GET /v1/workspaces/{workspace}/provided` shows the services, the route and the `key-auth` that the plugin brings.

Anthropic answers the format of OpenAI for tests and comparisons, and does not recommend it for production: prompt caching is not available there. Prefer its own format for `anthropic`.

## On a service

The plugin also works on a service that you write, with its route and its authentication. Use it for one format and one provider, with different options for each consumer.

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

### Providers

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

#### Ollama

- Leave `stream_usage` on: without it, Ollama does not give the consumption of a stream.
- When it only listens on `127.0.0.1`, Ollama answers 403 to the names that it does not know. IP addresses, `localhost`, `host.docker.internal` and the names in `.local` pass.
- `format: anthropic`, without `path`, works too, except the count of tokens before a call.

## When a provider fails

The next provider of the list `providers` that has the model takes over. Each one is a provider that Soaig knows or a service of the workspace, which needs no route. A service that is turned off is skipped. Here, a service named `openai` only shortens the wait before `mistral` is tried:

```yaml
services:
  - { name: openai, protocol: https, host: api.openai.com, path: /v1, read_timeout: 60000 }

plugins:
  - name: openai
    plugin: llm-proxy
    paths: [/openai]
    config:
      providers:
        - provider: openai
          models: { fast: a-model-of-openai }
        - provider: mistral
          models: { fast: a-model-of-mistral }
```

The next provider is tried when the one before cannot be reached, does not answer in time, or answers 401, 402, 403, 408, 429, 500, 502, 503, 504, 520 to 524 or 529. Any other answer goes to the client: the request itself is wrong, or it worked. The client receives the answer of the last provider, whatever it is.

- **One format.** The gateway does not translate: a request in the format of OpenAI can only go to a service compatible with OpenAI, and one in the format of Anthropic to a service compatible with Anthropic. The table above tells which.
- **Models.** `models` gives the model to use in place of the one that the client asked for. A model that is not in it is not tried there.
- **Before the answer only.** Once a stream has begun, a failure cuts it as before.
- **Timeouts.** Every request starts with the first provider. When it accepts connections but stays silent, each request waits for its `read_timeout`, which is also the longest silence inside an answer: lower it if your models answer fast. The `retries` of a service come before the next provider.
- **What stays with the first provider.** Embeddings, unless the model keeps its name: the vectors of two models cannot be compared. The calls of Responses that continue a stored conversation, with `previous_response_id` or `conversation`. The count of tokens and the list of the models.
- **Data.** Prompts go to each provider that is tried. Only list the ones that may receive them.

A request that names something else stored at the first provider, such as a file, fails at the next one, and the client receives that error.

The logs name the service that answered, and `failures` lists the ones before it with their status. The metric `soaig_http_fallbacks_total` of [`prometheus`](../prometheus) counts them, and the portal shows the state of each service. A budget counts the answer that the client receives: a provider may also bill a call that the gateway gave up after a timeout.

### Replace fallbacks

On a service, the option `fallbacks` lists the other providers. It is deprecated: it works as before until version 1.0, which removes it. `providers` does the same with less to write. To move:

1. Give the plugin the `paths` of the route, in place of its `service`.
2. List the first service, then the ones of `fallbacks`, in `providers`. A `secret` is only needed when its name is not the one of the provider.
3. Write in `models`, for each provider, every name that clients use, those of `aliases` included. Another name is then refused.
4. Remove the route and its `key-auth`: the plugin brings its own. Move the other plugins of the route or of the service to `route:` with the name of this plugin.

`providers` has no equivalent for options that differ by consumer, nor for `stream_usage: false` on a service of your own. Tell us in an [issue](https://github.com/soaig-org/soaig-core/issues) if you need one.

## What passes

Only the calls whose tokens can be counted, and the ones that consume none: `/chat/completions`, `/responses`, `/embeddings`, `/messages`, the count of tokens, the list of the models, and [what is left of a token budget](../token-budget#follow-the-consumption). Anything else gets a 404, because the key of the gateway would also open the files and the batches of your account.

- A background call of Responses is refused: its consumption never comes back through the gateway.
- `models` lists the models that clients may call. A plugin on a consumer replaces the one of the service, for instance with a longer list.
- A field written twice, or `Model` in place of `model`, gets a 400: some providers would read another value than the one that the gateway checked.
- The provider does not receive the key, the cookies nor the address of the client, nor the name of the consumer.

## Tokens

The consumption comes from the answer of the provider, streams included. The [`prometheus`](../prometheus) plugin counts it in `soaig_llm_tokens_total`, [`opentelemetry`](../opentelemetry) adds it to the spans, and [`http-log`](../http-log) and [`fluent-bit`](../fluent-bit) put it under `llm` in their entries. [`token-budget`](../token-budget) and [`agent-guard`](../agent-guard) set limits on it.

Chat Completions only gives the consumption of a stream when the request asks for it. The plugin asks, and removes the additional event when the client did not want it. Turn `stream_usage` off only for a service that refuses `stream_options`. Mistral does not document this field and gives the consumption without it. With a service that never gives it, the metrics count nothing for a stream, and `token-budget` keeps its estimate.

Prompts and answers are never stored. The request is changed only where it must be, so that the prompt cache of the provider still works.

## Limits

- An answer that is not a stream, or one event of a stream, is not read above 8 MB. It still reaches the client.
- The fallbacks were tested with false providers, not with two real ones.
- WebSocket connections to a provider are not supported.
