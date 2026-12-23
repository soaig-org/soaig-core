# 0025. Send a request to another service when the first one fails

## Context

A provider of models has outages, and refuses calls when it is overloaded. An application that depends on one stops with it. The retries of nginx do not help: they send the same request to another target of the same service, while another provider has its own address, key and names of models. Nginx also never repeats a POST that it has sent.

Reading the answers in Lua to choose what to do would delay every stream, and would replace the proxy of nginx by our own.

## Decision

- The plugin `llm-proxy` has a list of `fallbacks`, rather than a plugin beside it. It already knows the key, the model and how to change the body.
- A fallback names a service of the workspace. Address, TLS, timeouts, targets and health checks are those of the service, and the portal shows its state like any other.
- All of them speak the format of the first one. The gateway still translates nothing: a translation would lose what makes each provider different, such as tools, caches and reasoning.
- nginx does the work. A request with another service to go to is sent from a location that intercepts the failures: 401, 402, 403, 408, 429, 500, 502, 503, 504, 520 to 524 and 529. Other answers are streamed as before. The last service is called without interception: the client receives its answer, whatever it is.
- Another 4xx means that the request is wrong, and goes to the client.
- The headers and the query start again from what they were when `llm-proxy` ran. The credentials that a later plugin added for one provider never reach another.
- The SDK offers this to every plugin, as `soaig.request.fall_back`.
- In the schema of a plugin, `"x-soaig-entity": "service"` marks a field that names a service. The compiler refuses a name that does not exist, and the portal shows a list.

## Consequences

- Nothing changes once an answer has begun: a stream that is cut stays cut.
- Each request starts with the first provider. One that is silent makes every request wait for its `read_timeout`. A memory of the failures would avoid it, at the price of one more state to explain.
- A call given up after a timeout may have been billed by the provider. The budgets only count the answer that the client receives.
- A conversation stored at a provider, and the vectors of an embedding model, only make sense there. Those calls are not sent to another provider or model.
- The body stays in memory until the answer begins, for the calls that have fallbacks.
- There are 4 fallbacks at most: nginx allows 10 changes of location for a request.
