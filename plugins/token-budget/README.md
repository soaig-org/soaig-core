# token-budget

Gives each consumer an amount of LLM tokens per day or per month. It needs [`llm-proxy`](../llm-proxy) on the same route, and refuses every request without it. For an `llm-proxy` with paths of its own, `route` is the name of that plugin.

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

The first plugin applies to each consumer, with a count of its own. The second one replaces it for `ann`. Requests without consumer are counted by IP address, and an IPv6 address with its whole /64. Every option is in [`schema.json`](schema.json).

## How it counts

1. Before the call, the plugin holds an estimate of the input and `expected_output` tokens. Parallel calls then see each other.
2. At the end, the consumption given by the provider replaces the estimate. A call that failed is given back.
3. When nothing is left, the next call gets a 429, with `Retry-After` and `X-Should-Retry: false`. The SDKs of OpenAI and Anthropic then stop, where they would try again.

A call that has started is never cut. Responses carry `X-Token-Budget-Limit`, `X-Token-Budget-Remaining` and `X-Token-Budget-Reset`, for the budget that is the closest to its end. While a call runs, what remains is an estimate.

## Follow the consumption

An administrator reads the budgets of every consumer in the Admin API, for all gateways together. `workspace` and `consumer` are optional:

```bash
curl -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" "http://localhost:8001/v1/token-budgets?workspace=default&consumer=ann"
```

```json
{"items": [{"workspace": "default", "consumer": "ann", "plugin_id": "…", "window": "month", "limit": 20000000, "used": 1250000,
  "remaining": 18750000, "resets_at": "2027-01-01T00:00:00Z", "shared": true, "last_used_at": "2026-12-23T09:12:40Z"}]}
```

A consumer reads its own budgets on the gateway, with its key, at `/token-budget` under the path of the route. The call consumes no token, and works when nothing is left:

```bash
curl -H "Authorization: Bearer $SOAIG_KEY" https://gateway.example.com/openai/token-budget
```

```json
{"budgets": [{"window": "month", "limit": 20000000, "used": 1250000, "remaining": 18750000, "resets_at": "2027-01-01T00:00:00Z"}]}
```

- `used` follows the weights below, and holds an estimate for the calls that run.
- The Admin API is up to 10 seconds late. A consumer that made no call in the current window is not in its list, nor are the clients without consumer.
- It shows the current windows, not the past ones. For the history, use the metrics or the logs, see [`llm-proxy`](../llm-proxy#tokens).
- A budget that another plugin replaced stays in the list until its window ends.
- Without `shared`, `used` adds what each gateway counted alone, and can go past the limit.

## Weights

An agent sends its whole history with each call, and most of it comes from the cache of the provider, for a lower price. Give each kind of token the weight of its price:

```yaml
weights: { input: 1, cached_input: 0.1, cache_write: 1.25, output: 5 }
```

These are examples: look at the prices of your model. Every weight is 1 by default. To limit an amount of money, with a price for each model, see [`pricing`](../pricing#give-each-consumer-its-own). It only warns unless its option `over_budget` is `block`, when this plugin always refuses. [Which one to choose](../pricing#this-plugin-or-token-budget).

## Limits

- The last call can go past the budget, by its whole consumption.
- When a stream is cut, the provider does not always give its consumption. The plugin keeps the estimate, or one token for each event received if there were more.
- With `shared`, gateways exchange their counts four times per second. Without it, each gateway counts alone and starts from zero when it restarts. For a budget by month, use a Redis that writes to disk.
- Days and months start at midnight, UTC.
