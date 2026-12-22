# agent-guard

Stops an AI agent that turns in circles, or whose session goes on for too long. It needs [`llm-proxy`](../llm-proxy) on the same route, and refuses every request without it.

```yaml
plugins:
  - name: guard
    plugin: agent-guard
    service: openai
    config:
      max_repeats: 5
      max_calls: 200
      max_tokens: 2000000
```

Every option is in [`schema.json`](schema.json).

## Loops

An agent sends its history with each call. When the last `max_repeats` tool calls in it have the same name and the same arguments, the answer is a 400 with the code `agent_loop_detected`. Nothing is stored. A new message of the user starts the count again.

An agent that waits for something, and asks for its state again and again, looks like a loop: raise `max_repeats` for it, or set it to 0.

When the history stays at the provider, for instance with `previous_response_id`, the request does not hold it and loops cannot be seen. The limits of the session still apply.

## Sessions

The agent names its session in the `X-Session-ID` header. After `max_calls` calls or `max_tokens` tokens, the answer is a 429 with the code `session_limit_reached`. The limits start again `session_ttl` seconds after the first call.

A client chooses its session, and can leave it out: these limits protect an agent from itself. To limit a client, use [`token-budget`](../token-budget).
