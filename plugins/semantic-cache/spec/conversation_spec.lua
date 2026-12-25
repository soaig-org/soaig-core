local cjson = require "cjson.safe"
local conversation = require "plugins.semantic-cache.conversation"

describe("semantic-cache, conversation", function()
  local function read(messages, more)
    local request = more or {}
    request.messages = messages
    return conversation.read(request)
  end
  local function user(content) return { role = "user", content = content } end

  -- As LangChain sends them.
  local function openai(id)
    return {
      { role = "system", content = "Help." }, user("Where?"),
      { role = "assistant", content = cjson.null, tool_calls = {
        { id = id, type = "function", ["function"] = { name = "search", arguments = "{}" } },
        { id = id, type = "custom", custom = { name = "run" } },
      } },
      { role = "tool", tool_call_id = id, content = "here" },
    }
  end
  local function anthropic(id)
    return {
      user({ { type = "text", text = "Where" }, { type = "text", text = "is it?" } }),
      { role = "assistant", content = { { type = "text", text = "I look." }, { type = "tool_use", id = id, name = "search", input = { id = 1 } } } },
      user({ { type = "tool_result", tool_use_id = id, content = "here" } }),
    }
  end

  it("finds the question and the tools called since", function()
    local seen = read(openai("a"))
    assert.equal("Where?", seen.question)
    assert.same({ "search", "run" }, seen.tools)
    seen = read(anthropic("a"))
    assert.equal("Where\nis it?", seen.question)
    assert.same({ "search" }, seen.tools)
    assert.same({}, read({ user("Where?") }).tools)
  end)

  it("gives the same context at each step of an agent, and to another question", function()
    local start = read({ { role = "system", content = "Help." }, user("Which one?") }).context
    assert.equal(start, read(openai("a")).context)
  end)

  it("ignores the identifiers that change each time", function()
    for _, history in ipairs({ openai, anthropic }) do
      local first, second = history("a"), history("b")
      first[#first + 1], second[#second + 1] = user("And then?"), user("And then?")
      assert.equal(read(first).context, read(second).context)
    end
  end)

  it("sees everything else that changes the answer", function()
    local seen = {}
    local other = anthropic("a")
    other[2].content[2].input.id = 2
    other[4] = user("Hi")
    local same = anthropic("a")
    same[4] = user("Hi")
    for _, context in ipairs({
      read({ user("Hi") }).context, read({ user("Hi") }, { temperature = 1 }).context,
      read({ user("Hi") }, { temperature = "1" }).context, read({ user("Hi") }, { user = "ann" }).context,
      read({ user("Hi") }, { tools = { { type = "function" } } }).context,
      read({ { role = "user", name = "ann", content = "Hi" } }).context,
      read({ user("Hello"), user("Hi") }).context, read(same).context, read(other).context,
    }) do
      assert.is_nil(seen[context])
      seen[context] = true
    end
  end)

  it("leaves alone what it cannot read or repeat", function()
    for _, messages in ipairs({
      {}, { "text" }, { user("  ") }, { user(("x"):rep(8001)) }, { user({}) }, { user({ { type = "image_url" } }) },
      { user("Hi"), { role = "assistant", content = "The answer is" } },
      { user("Hi"), { role = "system", content = "Be short." } },
      { user("Hi"), user({ { type = "tool_result" }, { type = "text", text = "And?" } }) },
      { { role = "tool", content = "alone" } },
    }) do
      assert.is_nil(read(messages))
    end
    for _, more in ipairs({
      { conversation = "c" }, { n = 2 }, { tools = { { type = "web_search_20250305" } } }, { tools = { "search" } },
    }) do
      assert.is_nil(read({ user("Hi") }, more))
    end
    assert.is_nil(conversation.read({ messages = "Hi" }))
    assert.is_table(read({ user("Hi") }, { n = 1, conversation = cjson.null, tools = { { name = "a" } } }))
  end)

  it("knows the answer that ends the work", function()
    local STOP = '{"choices":[{"finish_reason":"stop"}]}'
    assert.is_true(conversation.is_final("chat", false, STOP))
    assert.is_true(conversation.is_final("chat", true, "data: " .. STOP .. "\n\ndata: [DONE]\n\n"))
    assert.is_true(conversation.is_final("messages", false, '{"stop_reason": "end_turn"}'))
    assert.is_true(conversation.is_final("messages", true, 'data: {"stop_reason":"end_turn"}\n\ndata: {"type":"message_stop"}\n\n'))
    for _, body in ipairs({
      '{"choices":[{"finish_reason":"tool_calls"}]}', '{"choices":[{"finish_reason":"length"}]}', STOP:sub(1, -2),
      '{"choices":[{"finish_reason":"stop","message":{"tool_calls":[{"id":"a"}]}}]}',
      cjson.encode({ choices = { { finish_reason = "length", message = { content = STOP } } } }),
    }) do
      assert.is_false(conversation.is_final("chat", false, body))
    end
    assert.is_false(conversation.is_final("chat", true, "data: " .. STOP .. "\n\n"))
  end)
end)
