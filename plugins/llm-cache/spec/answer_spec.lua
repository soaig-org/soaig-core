local answer = require "plugins.llm-cache.answer"

describe("llm-cache answer", function()
  it("only repeats what depends on the request alone", function()
    for _, request in ipairs({
      {}, { conversation = ngx.null }, { tools = ngx.null }, { tools = {} }, { tools = { { name = "a" } } },
      { tools = { { type = "function" }, { type = "custom" }, { type = ngx.null } } },
    }) do
      assert.is_true(answer.is_repeatable(request))
    end
    for _, request in ipairs({
      { conversation = "c" }, { container = "c" }, { mcp_servers = { {} } }, { web_search_options = {} },
      { tools = { { type = "function" }, { type = "web_search" } } }, { tools = { "a" } },
    }) do
      assert.is_false(answer.is_repeatable(request))
    end
  end)

  it("recognizes a whole document", function()
    for _, body in ipairs({ "{}", '{"error":null}', '{"status":"completed"}', '{"data":[]}' }) do
      assert.is_true(answer.is_whole("chat", false, body))
    end
    for _, body in ipairs({ "", '{"choices":[', '"text"', '{"error":{"code":1}}', '{"status":"failed"}' }) do
      assert.is_false(answer.is_whole("chat", false, body))
    end
  end)

  it("recognizes a whole stream", function()
    local text = 'data: {"choices":[{"delta":{"content":"\\ndata: [DONE] \\"type\\":\\"message_stop\\""}}]}\n\n'
    assert.is_true(answer.is_whole("chat", true, text .. "data: [DONE]\n\n"))
    assert.is_true(answer.is_whole("responses", true, 'data: {"type":"response.completed","response":{}}\n\n'))
    assert.is_true(answer.is_whole("messages", true, 'event: message_stop\ndata: {"type": "message_stop"}\n\n'))
    for _, operation in ipairs({ "chat", "responses", "messages", "embeddings" }) do
      assert.is_false(answer.is_whole(operation, true, text))
    end
    assert.is_false(answer.is_whole("responses", true, 'data: {"type":"response.incomplete"}\n\n'))
    for _, body in ipairs({ 'data: {"error":{}}\n\ndata: [DONE]\n\n', text .. 'data: {"error":{}}\n\ndata: [DONE]\n\n' }) do
      assert.is_false(answer.is_whole("chat", true, body))
    end
  end)
end)
