# semantic-cache

Gives again the final answer of an agent when the same question comes back in other words. The agent receives it at once: it calls neither its tools nor its model again. It needs [`llm-proxy`](../llm-proxy) on the same route, and nothing changes in the code of the agent.

```yaml
plugins:
  - name: llm
    plugin: llm-proxy
    paths: [/llm]
    config: { providers: [{ provider: mistral }] }
  - name: known-questions
    plugin: semantic-cache
    route: llm
    config:
      mode: observe
      ttl: 86400
      embeddings: { provider: mistral, model: a-model-of-embeddings }
      judge: { provider: mistral, model: a-small-model }
      tools: [search_docs]
```

```python
model = ChatOpenAI(base_url="https://gateway.example.com/llm", api_key=SOAIG_KEY, model="a-model")
agent = create_agent(model, tools=[search_docs])
```

It helps where questions come back: support, FAQ, search in a documentation. It does almost nothing for an agent that acts, or that reads the data of one person. For requests that are exactly the same, [`llm-cache`](../llm-cache) is enough and needs no other model. Both work together.

Every option is in [`schema.json`](schema.json).

## Start by observing

By default, `mode: observe` serves nothing. It does everything else, the calls to both models included, and tells what it would have given:

1. Turn on `log_questions`, if your logs may hold the questions.
2. In the logs, read `question` and `close_question` where `semantic_cache.result` is `similar`: would one answer do for both?
3. When it is right often enough for you, set `mode: serve`.

## How a question is recognised

1. Everything but the last question must be the same: the model, the instructions, the tools, the options and the earlier messages.
2. The same words get the answer at once.
3. Otherwise the model of `embeddings` turns the question into a vector, and the gateway looks for the closest question, at `similarity` or more.
4. Questions whose numbers or addresses differ are left out: "sales of 2025" is not "sales of 2026".
5. The model of `judge` says whether both want the same answer. Anything but a yes, and the call goes on. Its yes is remembered for these words.

The header `Cache-Status`, the logs and the metric `soaig_semantic_cache_requests_total` give the result:

| Result | Meaning |
| --- | --- |
| `same` | The same words |
| `similar` | Other words, and the judge agrees |
| `rejected` | Other words, and the judge does not agree |
| `miss` | No close question |
| `error` | One of the two models did not answer |

The header is `Soaig-Semantic; hit` when the answer comes from the cache, and `Soaig-Semantic; fwd=miss` otherwise, with the result in `detail`.

- **`similarity`** depends on the model of embeddings. Lower it when good questions end in `miss`, and raise it when most end in `rejected`: each one costs a call to the judge.
- **The judge** answers with one word. Choose a small and fast model that does not write its reasoning.
- **Instructions that change** at each call, such as the time to the second, make each question a new one. Give the date only, or a tool that tells the time.

## What is kept

The answer that ends the work of an agent, in Chat Completions or in the Messages of Anthropic, whole or as a stream. A question that the model answers without any tool counts too.

Never kept:

- the answer of an agent that called a tool that is not in `tools`. Only list a tool whose result is the same for everyone and that changes nothing. A tool that reads an order or sends a mail is neither;
- an answer that was cut, or that asks for a tool;
- a call where the provider runs tools itself or reads a stored conversation;
- a question with an image, or of more than 8,000 bytes;
- the answer of another provider, when the first one failed;
- an answer larger than `max_bytes`, 1 MiB by default.

An answer may be old by `ttl` seconds, with what the tools said then. A client that wants a new one sends `Cache-Control: no-cache`, and `no-store` stays out of the cache. To forget everything, raise `generation` by one.

## Who receives an answer

By default, only the client whose agent received it first. `per_client: false` shares the answers between everyone. A client is:

1. its consumer;
2. without a consumer, the token or the session that [`jwt`](../jwt) or [`oidc`](../oidc) accepted. A renewed one is a new client, which starts without any answer;
3. without a token either, its IP address. People behind the same address then share their answers.

The gateway knows the key of the agent, not the person who talks to it. When the instructions or the field `user` name this person, the answers stay apart. When only a tool knows who it is, do not put this tool in `tools`.

## The two models

`embeddings` and `judge` each name a provider that Soaig knows, `openai`, `mistral`, `gemini` or `ollama`, or a service of the workspace that speaks the format of OpenAI. The keys are the ones of [`llm-proxy`](../llm-proxy). These providers receive the questions: use `ollama` to keep them on your machines.

When a model does not answer within `timeout`, the call goes on, and the worker does without this model for 10 seconds.

Their tokens are in the metric `soaig_semantic_cache_tokens_total`. They count in no [`token-budget`](../token-budget), and [`pricing`](../pricing) does not know their cost: watch this metric, or set a limit at the provider. An answer from the cache takes nothing from a budget either.

## Limits

- A judge can be wrong. With Qwen2.5 3B, on 20 pairs of questions written for the test, it accepted none of the 10 wrong ones and refused 5 of the 10 good ones.
- A question that was never asked waits for the model of embeddings, then for the judge when a close one exists.
- Each gateway keeps its own answers, in its memory, up to `SOAIG_CACHE_SIZE` for all the plugins. A restart empties it.
- 1,000 questions for one agent and one client. Then a new one replaces another.
- The Responses API of OpenAI is not supported: its calls go through.
- Tried with an agent of LangChain 1.7, all-MiniLM-L6-v2 and Qwen2.5 3B, and a false model for the agent. OpenAI, Mistral and Gemini were not tried.
