local cjson = require "cjson.safe"
local history = require "plugins.agent-guard.history"
local plugin = require "plugins.agent-guard.handler"
local soaig = require "soaig"

describe("agent-guard", function()
  local request

  before_each(helpers.reset)
  after_each(helpers.reset)

  local function prepare(options)
    options._id, options.session_header, options.session_ttl = "b1", "X-Session-ID", 3600
    options.max_repeats = options.max_repeats or 0
    return options
  end

  local function call(conf, options)
    options = options or {}
    request = helpers.context({
      headers = { ["X-Session-ID"] = options.session }, consumer = not options.anonymous and { id = options.consumer or "c1" } or nil,
    })
    if options.llm ~= false then
      soaig.llm.start(options.llm or { operation = "chat", request = {} })
    end
    plugin.access(conf)
    if options.usage then
      soaig.llm.call().usage = options.usage
    end
    if not request.exited then
      plugin.log(conf)
    end
    return request
  end

  local function code()
    return request.exited, cjson.decode(request.body()).error.code
  end

  it("limits the calls of a session", function()
    local conf = prepare({ max_calls = 2 })
    assert.is_nil(call(conf, { session = "s1" }).exited)
    assert.is_nil(call(conf, { session = "s1" }).exited)
    call(conf, { session = "s1" })
    assert.same({ 429, "session_limit_reached" }, { code() })
    assert.is_nil(call(conf, { session = "s2" }).exited)
    assert.is_nil(call(conf, { session = "s1", consumer = "c2" }).exited)
    assert.is_nil(call(conf, { session = "s1", anonymous = true }).exited)
    for _ = 1, 5 do
      assert.is_nil(call(conf).exited)
      assert.is_nil(call(conf, { session = "" }).exited)
    end
  end)

  it("limits the tokens of a session", function()
    local conf = prepare({ max_tokens = 100 })
    assert.is_nil(call(conf, { session = "s1", usage = { input = 60, output = 30 } }).exited)
    assert.is_nil(call(conf, { session = "s1", usage = { input = 60, output = 30 } }).exited)
    call(conf, { session = "s1" })
    assert.same({ 429, "session_limit_reached" }, { code() })
  end)

  local function repeats(operation, messages, limit)
    return history.repeats(operation, { [operation == "responses" and "input" or "messages"] = messages }, limit or 10)
  end

  local function chat(name, arguments)
    return { role = "assistant", tool_calls = { { type = "function", ["function"] = { name = name, arguments = arguments } } } }
  end

  it("counts repeated tool calls in Chat Completions", function()
    local result = { role = "tool", content = "x" }
    assert.equal(0, repeats("chat", {}))
    assert.equal(0, repeats("chat", "text"))
    assert.equal(0, repeats("chat", { "text" }))
    assert.equal(3, repeats("chat", { chat("a", "{}"), result, chat("a", "{}"), result, chat("a", "{}"), result }))
    assert.equal(1, repeats("chat", { chat("a", "{}"), chat("b", "{}"), chat("a", "{}") }))
    assert.equal(1, repeats("chat", { chat("a", "{}"), chat("a", '{"x":1}') }))
    assert.equal(1, repeats("chat", { chat("a", "{}"), { role = "user", content = "again" }, chat("a", "{}") }))
    assert.equal(2, repeats("chat", { chat("a", "{}"), chat("a", "{}"), chat("a", "{}") }, 2))
    local custom = { tool_calls = { { type = "custom", custom = { name = "c", input = "x" } } } }
    assert.equal(2, repeats("chat", { custom, custom }))
  end)

  it("counts repeated tool calls in Responses", function()
    local item = { type = "function_call", name = "a", arguments = "{}" }
    local output = { type = "function_call_output", output = "x" }
    assert.equal(2, repeats("responses", { item, output, item, output }))
    assert.equal(1, repeats("responses", { item, { role = "user", content = "again" }, item }))
    assert.equal(1, repeats("responses", { item, { type = "custom_tool_call", name = "a", input = "{}"  },
      { type = "custom_tool_call", name = "b", input = "y" } }))
  end)

  it("counts repeated tool calls of Anthropic", function()
    local function use(input)
      return { role = "assistant", content = { { type = "text", text = "x" }, { type = "tool_use", id = "1", name = "a", input = input } } }
    end
    local result = { role = "user", content = { { type = "tool_result", tool_use_id = "1" }, { type = "text", text = "note" } } }
    assert.equal(2, repeats("messages", { use({ p = { 1 } }), result, use({ p = { 1 } }), result }))
    assert.equal(1, repeats("messages", { use({ p = { 1 } }), result, use({ p = { 1, 2 } }), result }))
    assert.equal(1, repeats("messages", { use({ p = 1, q = 1 }), result, use({ p = 1 }), result }))
    assert.equal(1, repeats("messages", { use({}), result, { role = "user", content = "again" }, use({}) }))
  end)

  it("stops an agent that loops", function()
    local conf = prepare({ max_repeats = 2 })
    local loop = { operation = "chat", request = { messages = { chat("a", "{}"), chat("a", "{}") } } }
    call(conf, { llm = loop })
    assert.same({ 400, "agent_loop_detected" }, { code() })
    assert.equal("false", request.header["X-Should-Retry"])
    assert.is_nil(call(prepare({ max_repeats = 3 }), { llm = loop }).exited)
    assert.is_nil(call(prepare({}), { llm = loop }).exited)
    assert.is_nil(call(conf, { llm = { operation = "embeddings", request = {} } }).exited)
  end)

  it("leaves a request without tokens alone, and needs llm-proxy", function()
    local conf = prepare({ max_calls = 1, max_repeats = 2 })
    for _ = 1, 3 do
      assert.is_nil(call(conf, { session = "s1", llm = {} }).exited)
    end
    call(conf, { llm = false })
    assert.same({ 500, "internal_error" }, { code() })
  end)

  it("lets traffic pass when memory is full", function()
    local add = stub(soaig.counters, "add", function() return nil, "no memory" end)
    call(prepare({ max_calls = 1 }), { session = "s1" })
    add:revert()
    assert.is_nil(request.exited)
    assert.matches("no memory", request.logs[1].message)
  end)

  it("ignores the items of a history that are not objects", function()
    local odd = { 1, "text", cjson.null, true }
    for operation, messages in pairs({
      chat = { { role = "assistant", tool_calls = odd } }, messages = { { role = "assistant", content = odd } },
    }) do
      assert.has_no.errors(function() history.repeats(operation, { messages = messages }, 3) end)
    end
  end)
end)
