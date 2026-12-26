# 0059. Keep the final answer of an agent, and have a model check each close question

## Context

[`llm-cache`](0033-llm-cache.md) compares the requests byte for byte, so the same question in other words is paid again. Agents make it worse: one question takes several calls, one for each tool, before the answer.

A usual semantic cache turns each prompt into a vector and serves what is close enough. We measured this closeness on 14 pairs of questions, with the model all-MiniLM-L6-v2. "Convert 100 EUR to USD" and "Convert 100 USD to EUR" are at 0.98. "What is your refund policy?" and "Can I get my money back?" are at 0.52. No threshold separates the questions that want the same answer from the others.

An agent adds two problems. A call that asks for a tool holds arguments, such as the number of an order, that belong to one question only. And the gateway does not see on whose behalf an agent calls: the result of a tool may be private.

## Decision

- A plugin of its own, `semantic-cache`. `llm-cache` stays exact, runs first, and works without any other model.
- It keeps the last answer of an agent with the question that started its work. An agent that receives this answer calls neither its tools nor its model again.
- Only the text of the last question is compared by its meaning. Everything else, such as the instructions, the tools and the earlier messages, must be the same. The identifiers that link a tool to its result change each time and do not count.
- `tools` lists the tools whose result is the same for everyone and changes nothing. An answer that needed another tool is not kept. The list is empty by default.
- Vectors only choose the candidate. Its numbers and addresses must be the same, then a small model says whether both questions want the same answer. Without its yes, the call goes on.
- The plugin starts in the mode `observe`, which serves nothing and tells what it would have served.
- No vector database: a gateway compares up to 1,000 questions for one agent and one client. With 1,024 dimensions this takes about 1.8 milliseconds, in four parts between which the worker serves other requests.
- No model in the image. Both come from providers, Ollama included.
- `soaig.service.call` lets a plugin call a service of the workspace, and several plugins may now observe the same answer with `soaig.response.observe`.

This changes the part of [0033](0033-llm-cache.md) that refuses a semantic cache. The rest of that record stays true.

## Consequences

- A question that was never asked waits for a call to a model of embeddings, and for the small model when a close one exists.
- A judge can be wrong. We tried Qwen2.5 3B on 20 pairs: it accepted none of the 10 wrong ones, and refused 5 of the 10 good ones. This is too few to promise anything, which is why `observe` is the default.
- An agent that acts, or reads the data of one person, gains almost nothing.
- Each gateway has its own answers. Sharing them through Redis can come later.
- LangChain can also ask a semantic cache by itself, in Redis. We did not write a server for it: each agent would need another configuration, and its cache compares the whole conversation, where the same instructions make every question look close.
