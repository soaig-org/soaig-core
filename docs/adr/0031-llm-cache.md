# 0031. Only give again the answer to the same request to a model

## Context

A call to a model is slow and has a price. Some come back without any change: tests of an agent, embeddings of the same documents. [`response-cache`](0030-response-cache.md) cannot help, because these calls are POST requests whose answer depends on the body.

Two kinds of cache exist. An exact one compares the requests byte for byte. A semantic one compares the meaning of the prompts, with a model that turns them into vectors: it answers more often, and sometimes with the answer to another question.

## Decision

- The plugin `llm-cache` is exact. It never gives a wrong answer, and needs no other model nor vector database.
- It is a plugin of its own. What is safe to keep depends on the formats of the providers, and `response-cache` stays a plain HTTP cache.
- It runs after `agent-guard` and before `token-budget`. A loop is still stopped, and an answer that costs nothing takes nothing from a budget.
- The request is compared as the provider would receive it, once `llm-proxy` replaced the name of the model. The answer is noted as the provider gave it: `llm-proxy` reads it again, and knows from the field `cached` of the call that nothing was consumed.
- An answer is kept when it says that it is whole. A stream that broke also has the status 200.
- A call where the provider runs tools or reads a conversation is left alone: its answer depends on more than the request.
- Here the client may ask for a new answer, with `Cache-Control: no-cache`. It pays for it with its own budget, and a model is often asked again on purpose.
- With `shared`, the answers are also in the Redis that the quotas already use. One exchange with Redis is short beside a call to a model. This is not true of most APIs, so `response-cache` stays in memory.
- Redis is never needed: past 250 milliseconds the call goes on, and the worker does without it for 10 seconds.

## Consequences

- A conversation gains nothing: each message makes a new request.
- The answers are in clear in Redis. The operator chooses it, by gateway with `SOAIG_REDIS_URL` and by plugin with `shared`, which is off by default.
- The answers and the counters of the quotas share the memory of one Redis. The documentation of the plugin gives the setting that protects the counters.
- `soaig.cache` gained the option `shared`, for every plugin.
