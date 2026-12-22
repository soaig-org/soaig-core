# token-budget

Gives each consumer an amount of LLM tokens per day or per month. It needs [`llm-proxy`](../llm-proxy) on the same route, and refuses every request without it.

```yaml
plugins:
  - name: default-budget
    plugin: token-budget
    service: openai
    config:
      budgets:
        - { window: day, tokens: 500000 }
        - { window: month, tokens: 5000000 }
      alert_at: 0.8
      shared: true
  - name: budget-of-ann
    plugin: token-budget
    service: openai
    consumer: ann
    config:
      budgets: [{ window: month, tokens: 20000000 }]
      shared: true
```

The first plugin applies to each consumer, with a count of its own. The second one replaces it for `ann`. Requests without consumer are counted by IP address. Every option is in [`schema.json`](schema.json).

## How it counts

1. Before the call, the plugin holds an estimate of the input and `expected_output` tokens. Parallel calls then see each other.
2. At the end, the consumption given by the provider replaces the estimate. A call that failed is given back.
3. When nothing is left, the next call gets a 429, with `Retry-After` and `X-Should-Retry: false`. The SDKs of OpenAI and Anthropic then stop, where they would try again.

A call that has started is never cut. Responses carry `X-Token-Budget-Limit`, `X-Token-Budget-Remaining` and `X-Token-Budget-Reset`, for the budget that is the closest to its end. While a call runs, what remains is an estimate.

## Weights

An agent sends its whole history with each call, and most of it comes from the cache of the provider, for a lower price. Give each kind of token the weight of its price:

```yaml
weights: { input: 1, cached_input: 0.1, cache_write: 1.25, output: 5 }
```

These are examples: look at the prices of your model. Every weight is 1 by default.

## Limits

- The last call can go past the budget, by its whole consumption.
- When a stream is cut, the provider does not always give its consumption. The plugin keeps the estimate, or one token for each event received if there were more.
- With `shared`, gateways exchange their counts four times per second. Without it, each gateway counts alone and starts from zero when it restarts. For a budget by month, use a Redis that writes to disk.
- Days and months start at midnight, UTC.
