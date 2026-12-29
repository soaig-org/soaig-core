local cjson = require "cjson.safe"
local plugin = require "plugins.token-budget.handler"
local soaig = require "soaig"

describe("token-budget", function()
  local NOON = 1798545600 -- 2026-12-29 12:00 UTC
  local now, request

  before_each(function()
    helpers.reset()
    now = NOON
  end)
  after_each(helpers.reset)

  local function prepare(budgets, options)
    options = options or {}
    local weights = { input = 1, cached_input = 1, cache_write = 1, output = 1 }
    for name, weight in pairs(options.weights or {}) do
      weights[name] = weight
    end
    return {
      _id = "b1", budgets = budgets, weights = weights, expected_output = options.expected_output or 0,
      alert_at = options.alert_at, shared = false,
    }
  end

  local function start(conf, options)
    options = options or {}
    request = helpers.context({ consumer = options.consumer or { id = "c1", name = "ann" }, status = options.status })
    request.time = function() return now end
    if options.anonymous then
      request.ctx.soaig.consumer = nil
    end
    if options.llm ~= false then
      soaig.llm.start(options.llm or { operation = "chat", request = options.request or {} })
    end
    plugin.access(conf)
    plugin.header_filter()
    return request
  end

  local function finish(conf, usage, options)
    options = options or {}
    local call = soaig.llm.call()
    call.usage, call.complete, call.events = usage, not options.cut, options.events
    request.status = options.status or 200
    plugin.log(conf)
  end

  local function usage(input, output, cached, written)
    return { input = input, cached_input = cached or 0, cache_write = written or 0, output = output }
  end

  local function left()
    return request.header["X-Token-Budget-Remaining"]
  end

  it("stops a consumer whose budget is used up", function()
    local conf = prepare({ { window = "day", tokens = 100 } })
    start(conf)
    assert.equal(100, left())
    assert.equal(100, request.header["X-Token-Budget-Limit"])
    assert.equal(43200, request.header["X-Token-Budget-Reset"])
    finish(conf, usage(70, 20))
    start(conf)
    assert.is_nil(request.exited)
    assert.equal(10, left())
    finish(conf, usage(50, 0))
    start(conf)
    assert.equal(429, request.exited)
    assert.equal(43200, request.header["Retry-After"])
    assert.equal("false", request.header["X-Should-Retry"])
    assert.equal("token_budget_exceeded", cjson.decode(request.body()).error.code)
    plugin.log(conf)
    assert.equal(140, soaig.counters.get("b1:consumer:c1:1:2026-12-29"))
    assert.is_nil(start(conf, { consumer = { id = "c2" } }).exited)
    assert.is_nil(start(conf, { anonymous = true }).exited)
    now = now + 43200
    assert.is_nil(start(conf).exited)
  end)

  it("counts by month", function()
    local conf = prepare({ { window = "month", tokens = 10 }, { window = "day", tokens = 1000 } })
    start(conf)
    assert.equal(2.5 * 86400, request.header["X-Token-Budget-Reset"])
    finish(conf, usage(10, 0))
    now = now + 86400
    assert.equal(429, start(conf).exited)
    -- What was held in the other budgets is given back.
    assert.equal(0, soaig.counters.get("b1:consumer:c1:2:2026-12-30"))
    now = now + 2 * 86400
    assert.is_nil(start(conf).exited)
    now = 1803859200 -- 2027-03-01
    start(conf)
    assert.equal(31 * 86400 - now % 86400, request.header["X-Token-Budget-Reset"])
  end)

  it("holds an estimate while the call runs", function()
    local conf = prepare({ { window = "day", tokens = 50 } }, { expected_output = 30 })
    start(conf, { request = { messages = { { content = ("word "):rep(16) } }, n = 1 } })
    assert.equal(0, left())
    assert.equal(429, start(conf).exited)
  end)

  it("keeps the budget whatever number the client asks for", function()
    for _, limit in ipairs({ "-1e999", "NaN", "-1000000000", "1e999" }) do
      helpers.reset()
      local conf = prepare({ { window = "day", tokens = 100 } }, { expected_output = 30 })
      start(conf, { request = cjson.decode('{"max_tokens":' .. limit .. "}") })
      assert.equal(70, left())
      finish(conf, nil, { status = 400 })
      assert.equal(0, soaig.counters.get("b1:consumer:c1:1:2026-12-29"))
    end
  end)

  it("holds the largest of the limits, and counts the events of an answer that does not tell", function()
    local conf = prepare({ { window = "day", tokens = 100 } }, { expected_output = 30 })
    start(conf, { request = { max_completion_tokens = 1, max_tokens = 20 } })
    assert.equal(80, left())
    finish(conf, nil, { events = 50 })
    assert.equal(50, soaig.counters.get("b1:consumer:c1:1:2026-12-29"))
  end)

  it("never gives tokens back for an answer that says to have read more from the cache than it received", function()
    local conf = prepare({ { window = "day", tokens = 100 } }, { weights = { cached_input = 0 } })
    start(conf)
    finish(conf, usage(10, 5, 50))
    assert.equal(5, soaig.counters.get("b1:consumer:c1:1:2026-12-29"))
  end)

  it("does not expect more than the client asks, nor count a picture as text", function()
    local function held(body, operation)
      helpers.reset()
      local conf = prepare({ { window = "day", tokens = 100000 } }, { expected_output = 1000 })
      start(conf, { llm = { operation = operation or "chat", request = body } })
      return 100000 - left()
    end
    assert.equal(1000, held({}))
    assert.equal(1000, held({ max_tokens = 64000 }))
    assert.equal(10, held({ max_tokens = 10 }))
    assert.equal(10, held({ max_completion_tokens = 10 }))
    assert.equal(10, held({ max_output_tokens = 10 }))
    assert.equal(1500, held({ input = ("A"):rep(100000) }, "embeddings"))
  end)

  it("follows the prices with weights", function()
    local conf = prepare({ { window = "day", tokens = 1000 } }, { weights = { cached_input = 0.1, cache_write = 2, output = 5 } })
    start(conf)
    finish(conf, usage(100, 10, 60, 20))
    -- 20 + 60 x 0.1 + 20 x 2 + 10 x 5
    start(conf)
    assert.equal(1000 - 116, left())
  end)

  it("gives back what an error did not consume", function()
    local conf = prepare({ { window = "day", tokens = 1000 } }, { expected_output = 100 })
    local function after(status)
      helpers.reset()
      start(conf)
      finish(conf, nil, { status = status, cut = true })
      start(conf)
      return 900 - left()
    end
    assert.equal(0, after(400))
    assert.equal(0, after(502))
    -- The provider went on when the client left or the gateway gave up.
    assert.equal(100, after(499))
    assert.equal(100, after(504))
    assert.equal(100, after(200))
  end)

  it("counts the events of a stream that was cut", function()
    local conf = prepare({ { window = "day", tokens = 10000 } })
    start(conf)
    finish(conf, usage(50, 1), { cut = true, events = 400 })
    start(conf)
    assert.equal(10000 - 450, left())
  end)

  it("warns once when a budget is nearly used up", function()
    local conf = prepare({ { window = "day", tokens = 100 } }, { alert_at = 0.8 })
    local function warnings(tokens)
      start(conf)
      finish(conf, usage(tokens, 0))
      return #request.logs
    end
    assert.equal(0, warnings(70))
    assert.equal(1, warnings(10))
    assert.matches("ann has used 80 of 100 tokens for this day", request.logs[1].message)
    assert.equal(0, warnings(5))
    start(conf, { anonymous = true })
    finish(conf, usage(90, 0))
    assert.matches("192.0.2.1 has used 90", request.logs[1].message)
  end)

  it("does not count a request without tokens", function()
    local conf = prepare({ { window = "day", tokens = 1 } })
    assert.is_nil(start(conf, { llm = {} }).exited)
    plugin.log(conf)
    assert.is_nil(left())
  end)

  it("tells a client what it used, even when nothing is left", function()
    local conf = prepare({ { window = "day", tokens = 100 }, { window = "month", tokens = 1000 } })
    local function ask()
      start(conf, { llm = { asks_budget = true } })
      plugin.log(conf)
      assert.equal(200, request.exited)
      return cjson.decode(request.body()).budgets
    end
    assert.same({ 0, 100 }, { ask()[1].used, ask()[1].remaining })
    start(conf)
    finish(conf, usage(120, 0))
    assert.same({
      { window = "day", limit = 100, used = 120, remaining = 0, resets_at = "2026-12-30T00:00:00Z" },
      { window = "month", limit = 1000, used = 120, remaining = 880, resets_at = "2027-01-01T00:00:00Z" },
    }, ask())
    assert.equal("no-store", request.header["Cache-Control"])
  end)

  it("refuses to run without llm-proxy", function()
    local conf = prepare({ { window = "day", tokens = 1 } })
    assert.equal(500, start(conf, { llm = false }).exited)
    assert.matches("llm%-proxy must run", request.logs[1].message)
  end)

  it("lets traffic pass when memory is full", function()
    local conf = prepare({ { window = "day", tokens = 1 } })
    local add = stub(soaig.counters, "add", function() return nil, "no memory" end)
    start(conf)
    finish(conf, usage(5, 0))
    add:revert()
    assert.is_nil(request.exited)
    assert.matches("no memory", request.logs[1].message)
  end)

  it("counts the whole network of an IPv6 client", function()
    local conf = prepare({ { window = "day", tokens = 10 } })
    local function status(ip)
      request = helpers.context({ var = { remote_addr = ip } })
      request.time = function() return now end
      soaig.llm.start({ operation = "chat", request = {} })
      plugin.access(conf)
      return request.exited
    end
    assert.is_nil(status("2001:db8:1:2::1"))
    finish(conf, usage(10, 0))
    assert.equal(429, status("2001:db8:1:2:ffff::9"))
    assert.is_nil(status("2001:db8:1:3::1"))
    assert.is_nil(status("unix:"))
  end)
end)
