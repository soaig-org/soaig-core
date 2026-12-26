# llm-cache

Gives again the answer of a model to a request that is exactly the same. The provider is not called: the answer comes at once, and costs no token. It needs [`llm-proxy`](../llm-proxy) on the same route.

```yaml
plugins:
  - name: openai-cache
    plugin: llm-cache
    service: openai
    config:
      ttl: 3600
```

It helps where the same request comes back: tests of an agent, embeddings of documents that did not change, a prompt that runs for each visit of a page. It does not help a conversation, where each message makes a new request.

The header `Cache-Status` tells what happened to a call:

| `Cache-Status` | Meaning |
| --- | --- |
| `Soaig; hit` | The answer comes from the cache. `Age` tells how old it is, in seconds |
| `Soaig; fwd=miss; stored` | The provider answered, and the answer is kept if it is whole |
| `Soaig; fwd=request; stored` | The same, because the client asked for a new answer |
| `Soaig; fwd=miss` | The provider answered, and the answer is not kept |
| None | The cache does not deal with this call |

Every option is in [`schema.json`](schema.json).

## The same request

Two calls share an answer when the provider would receive the same bytes: the same path and query, the same body, and the same headers `Anthropic-*` and `OpenAI-*`. One more space, another `temperature` or a date in the prompt makes another request. Nothing compares the meaning of two prompts, so a client never receives the answer to a question that is only close to its own. [`semantic-cache`](../semantic-cache) does it, for agents.

By default the calls must also come from the same consumer. Without one, they must come with the same token or session that [`jwt`](../jwt) or [`oidc`](../oidc) accepted, or from the same IP address when there is none either. `per_client: false` shares the answers between everyone. The clients still need their key.

A model may answer differently each time it is asked. With this plugin it does not, until `ttl` ends. A client that wants a new answer sends `Cache-Control: no-cache`: it replaces the one that was kept. With `Cache-Control: no-store`, the call stays out of the cache.

## What is kept

The answers 200 to the calls that consume tokens: Chat Completions, Responses, Messages and embeddings, whole or as a stream. A stream comes back as a stream, all at once.

Never kept:

- an answer that was cut, that holds an error, or that the Responses API did not complete;
- a call where the provider does more than read the request: its own tools, such as a web search, an MCP server, a container or a stored conversation. The tools that the client runs, of type `function` or `custom`, are fine;
- the answer of another provider, when `fallbacks` of `llm-proxy` had to call one;
- an answer larger than `max_bytes`, 1 MiB by default.

## With the other plugins

| Plugin | An answer from the cache |
| --- | --- |
| `rate-limiting` | Counts as a request |
| `agent-guard` | Counts as a call of the session, without tokens. A loop is still stopped |
| `token-budget` | Takes nothing from the budget, and is given even when the budget is used up |
| `prometheus`, logs, traces | No token. The logs have `hit` or `miss` in their field `cache` |

The metric `soaig_llm_cache_requests_total` counts the calls by route and by result, `hit` or `miss`.

## Several gateways

Each gateway keeps its answers in its memory, up to `SOAIG_CACHE_SIZE` for all the plugins, and a restart empties it. With `shared: true`, they also go to the Redis or Valkey of `SOAIG_REDIS_URL`, where the other gateways find them.

- When Redis does not answer within 250 milliseconds, the call goes on to the provider. The worker that saw it then does without Redis for 10 seconds.
- Redis receives the answers in clear, and only a digest of the requests. Protect it with a password and TLS (`rediss://`).
- The quotas may be in the same Redis. Give it a limit, `maxmemory`, and the policy `allkeys-lru`: what is used the least then leaves first. Without a policy, a full Redis refuses the quotas too.

To forget everything, on every gateway, raise `generation` by one.

## Limits

- Two calls that are the same and arrive together both go to the provider.
- The type of the content is kept, not the other headers of the provider, such as its limits or the number of the call.
- The tests run against a false provider. No real one was tried.
