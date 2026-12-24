# pricing

Gives a price to each call and a budget to each API. The control plane adds the calls of every gateway, and tells what each month cost by consumer, service, route and workspace.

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

## Set a budget

```yaml
plugins:
  - name: price-of-maps
    plugin: pricing
    service: maps
    config: { price: 0.005, currency: EUR, budget: 200, over_budget: block, alert_at: 0.8 }
```

The calls to the service `maps` may cost 200 EUR in a month. The scope of the plugin says what the budget covers: a service, a route, a consumer, or the whole workspace. Every call in this scope counts, even when a more specific plugin gives it another price. Give the budgets of one API and of one consumer to two plugins.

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

- With one gateway, the budget is exceeded by the price of one call at most. With several, each one learns what the others spent every 10 seconds, and they may exceed it by what they spend meanwhile.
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

## Which calls count

| Call | Counted |
| --- | --- |
| The service answers, even with a 4xx | Yes |
| The client leaves before the answer | Yes |
| The service fails with a 5xx, cannot be reached or is too slow | No |
| The gateway refuses it: key, quota, firewall | No |
| A plugin answers instead of the service, such as `mock` | No |
| The gateway tries several times, or several services | Once |

A WebSocket or a stream is one call. For the tokens of a model, see [`token-budget`](../token-budget).

## An estimate, not an invoice

- The gateways report every 10 seconds, and send their last counts when they stop. A gateway that is killed loses the calls that it had not reported.
- When the control plane is down, the gateways keep counting, and it catches up later.
- A new price applies to the next calls. The month then has one line for each price.
- Months start at midnight, UTC. Nothing is rounded.
- The costs of a consumer, a route or a service stay after its deletion. Those of a workspace are deleted with it.
- A gateway holds about 8,000 pairs of a consumer and a route, fewer when their names are long. Above it, it writes the missing calls in its logs.
- The plugin needs the control plane: in standalone mode, nothing reads its counts. A budget with `block` then holds for each gateway alone, since its start.
