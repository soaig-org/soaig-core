# pricing

Gives a price to the calls and to the tokens of the models, and a budget to each API and each consumer. The control plane adds the calls of every gateway, and tells what each month cost by consumer, service, route, model and workspace.

```yaml
plugins:
  - name: price-of-payments
    plugin: pricing
    service: payments
    config: { price: 0.012, currency: EUR }
  - name: price-for-acme
    plugin: pricing
    service: payments
    consumer: acme
    config: { price: 0.010, currency: EUR }
```

The second plugin replaces the first one for the consumer `acme`. Without a service, a route or a consumer, a price applies to the whole workspace. Every option is in [`schema.json`](schema.json).

## Price the tokens of the models

For the calls that [`llm-proxy`](../llm-proxy) sends to a model, give the prices of the provider, for a million tokens. These are examples: copy the ones of your contract, in its currency.

```yaml
plugins:
  - name: price-of-ai
    plugin: pricing
    route: ai
    config:
      currency: USD
      token_prices:
        - { provider: openai, model: large-1, input: 2, cached_input: 0.2, output: 10 }
        - { provider: anthropic, model: large-2, input: 3, cached_input: 0.3, cache_write: 3.75, output: 15 }
        - { provider: ollama, input: 0, output: 0 }
        - { input: 5, output: 25 }
```

- `provider` is the service that answers, and `model` the name that this provider knows, not an alias. After a fallback, the price is the one of the provider that answered.
- The first line that fits applies. The last one here has neither: it is the price of everything else. Finish with such a line, and no model is ever free by mistake.
- Without any line for a model, its tokens are counted at 0, and the logs of the gateway name it once.
- `cached_input` and `cache_write` cost as much as `input` without a price of their own.
- `price` adds to the tokens, for each call. It is 0 by default.
- An answer of `llm-cache` costs nothing.

Soaig holds no price itself: check yours when a provider changes them. When a client leaves in the middle of an answer, the provider does not always tell what it consumed, and the gateway then counts an estimate.

## Set a budget

```yaml
plugins:
  - name: price-of-maps
    plugin: pricing
    service: maps
    config: { price: 0.005, currency: EUR, budget: 200, over_budget: block, alert_at: 0.8 }
```

The calls to the service `maps` may cost 200 EUR in a month. The scope of the plugin says what the budget covers: a service, a route, a consumer, or the whole workspace. Every call in this scope counts, even when a more specific plugin gives it another price. Give the budgets of one API and of one consumer to two plugins.

### Give each consumer its own

```yaml
plugins:
  - name: price-of-ai
    plugin: pricing
    route: ai
    config:
      currency: USD
      token_prices: [{ input: 5, output: 25 }]
      consumer_budget: 20
      budget: 1000
      over_budget: block
  - name: more-for-ann
    plugin: pricing
    route: ai
    consumer: ann
    config:
      currency: USD
      token_prices: [{ input: 5, output: 25 }]
      budget: 100
      over_budget: block
```

Each consumer may spend 20 USD in a month, `ann` 100, and all of them together 1000. The plugin of `ann` replaces `consumer_budget` because it has the same route, or the same service, and a budget. It also replaces the prices: repeat them. The calls without consumer share one `consumer_budget`.

| `over_budget` | Once the budget is spent |
| --- | --- |
| `alert`, the default | The calls still pass |
| `block` | The gateways answer 429, code `budget_exceeded`, with `Retry-After`: the seconds until the next month. The service receives nothing |

Both warn when the part `alert_at` of the budget is spent, then when all of it is. The warnings are among the problems of the Admin API, and leave by email when the control plane has a mail server (`SOAIG_SMTP_SERVER`). The page Costs of the portal shows each budget, and so does the Admin API:

```bash
curl -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" "http://localhost:8001/v1/cost-budgets?workspace=default"
```

```json
{"month": "2026-12", "resets_at": "2027-01-01T00:00:00Z", "items": [{"plugin_id": "…", "workspace": "default", "name": "price-of-maps",
  "service": "maps", "currency": "EUR", "budget": 200, "spent": 163.5, "alert_at": 0.8, "over_budget": "block"}]}
```

To let the calls pass before the end of the month, raise the budget or choose `alert`: the gateways follow within seconds.

- With one gateway, the budget is exceeded by the price of one call at most. For a model, this price is only known after the answer: the gateway holds an estimate meanwhile, with 1,000 tokens of output at most. With several, each one learns what the others spent every 10 seconds, and they may exceed it by what they spend meanwhile.
- When the control plane is down, a gateway continues with the last total that it received and its own calls.
- An answer that a plugin gives without the service, such as `mock` or a cache, costs nothing, and still passes.
- A call whose price is in another currency does not count in the budget, and is refused with the others.

## Read the costs

The page Costs of the portal shows a month and exports it. The Admin API gives the same figures. `month` is the current one by default, and `workspace` is optional:

```bash
curl -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" "http://localhost:8001/v1/costs?month=2026-12&workspace=default"
```

```json
{"month": "2026-12", "months": ["2026-12"], "items": [{"workspace": "default", "service": "payments", "route": "payments", "consumer": "acme",
  "price": 0.01, "currency": "EUR", "calls": 48210, "cost": 482.1}]}
```

Add `format=csv` for a spreadsheet. `consumer` is missing for the calls without consumer.

The tokens have lines of their own, beside the one that counts the calls. `price` is then for a million:

```json
{"workspace": "default", "service": "openai", "route": "ai", "consumer": "ann", "price": 10, "currency": "USD", "calls": 0, "cost": 0.42,
  "provider": "openai", "model": "large-1", "token_type": "output", "tokens": 42000}
```

`model` is the name written in the prices, and missing for the tokens that took a price without model.

## This plugin or `token-budget`

| To limit | Use |
| --- | --- |
| An amount of money for a month, whatever the model | `pricing`, with `consumer_budget` or `budget` |
| A number of tokens for a day or a month, without any price | [`token-budget`](../token-budget) |

`token-budget` always refuses the calls over its limit. `pricing` only warns, unless `over_budget` is `block`. A consumer may have both: the first limit that it reaches refuses its calls.

## Which calls count

| Call | Counted |
| --- | --- |
| The service answers, even with a 4xx | Yes |
| The client leaves before the answer | Yes |
| The service fails with a 5xx, cannot be reached or is too slow | No, except for a model that is too slow: it has worked |
| The gateway refuses it: key, quota, firewall | No |
| A plugin answers instead of the service, such as `mock` | No |
| The gateway tries several times, or several services | Once |

A WebSocket or a stream is one call.

## An estimate, not an invoice

- The gateways report every 10 seconds, and send their last counts when they stop. A gateway that is killed loses the calls that it had not reported.
- When the control plane is down, the gateways keep counting, and it catches up later.
- A new price applies to the next calls. The month then has one line for each price.
- Months start at midnight, UTC. Nothing is rounded.
- The costs of a consumer, a route or a service stay after its deletion. Those of a workspace are deleted with it.
- A gateway holds about 8,000 pairs of a consumer and a route, fewer when their names are long. Each model takes up to four more places for each consumer. Above it, the gateway writes what is missing in its logs.
- Only the calls that `llm-proxy` serves have the price of their tokens. The ones that a plugin makes to a model by itself do not count.
- A model has one price for each kind of token. A provider that has others, for long prompts or for images, bills another amount.
- The plugin needs the control plane: in standalone mode, nothing reads its counts. A budget with `block` then holds for each gateway alone, since its start.
