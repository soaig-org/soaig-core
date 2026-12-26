# 0064. Price the tokens of the models in the plugin pricing, and give each consumer a budget

## Context

A call to a model has no fixed price: the provider bills its tokens, at a price for each model and each kind of token. The plugin `pricing` ([0037](0037-costs.md)) only knew a price for each call, and `token-budget` ([0022](0022-token-budgets.md)) a number of tokens, with weights in place of prices. One wants the real cost of each user, and to limit it to an amount of money.

## Decision

- The prices of the tokens are an option of `pricing`, not another plugin: the currency, the months, the budgets and the page Costs are already there. The budgets of [0050](0050-cost-budgets.md) then cover the tokens too.
- The administrator writes the prices, for a million tokens, as the providers publish them. Soaig ships no list: prices change without notice, and an old one would be wrong without saying so.
- The price is the one of the service that answered and of the model that it was asked, also after a fallback.
- The gateways count tokens, not money. The control plane multiplies, with the exact numbers of PostgreSQL. The tokens have a table of their own, beside the one of the calls: the previous version of the control plane, which runs during a deployment, still finds what it knows.
- The report names a model as the prices do, or not at all. A client may ask for any name, and each new one would take memory.
- Tokens without a price are counted at 0, and the logs name their model. Refusing them would stop the traffic for a missing line.
- A call holds an estimate in the budgets while it runs, then what it cost takes its place. The estimate moved from `token-budget` to the SDK, because two plugins now need it.
- `consumer_budget` gives the same amount to each consumer. A plugin of the same scope for one consumer, with a budget, replaces it: this is how a user gets more. The snapshot has a separate list for these budgets, because an older gateway would take one for the budget of all.
- The calls without consumer share one of these budgets. Leaving them out would let anybody spend without limit.

## Consequences

- The last call may go past a budget by its whole price, which is not known before the answer.
- A model takes up to four more lines in the memory of a gateway for each consumer, one for each kind of token. The memory holds fewer pairs of a consumer and a route than with calls only.
- One price for each kind of token: a provider that charges long prompts, images or the time that its cache lasts at another price costs more or less than Soaig says.
- A gateway older than this version counts the calls, not the tokens, and does not stop a consumer over its own budget. Update the gateways before writing these options.
