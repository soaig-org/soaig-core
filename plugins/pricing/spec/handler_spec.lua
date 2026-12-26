local cjson = require "cjson.safe"
local costs = require "soaig.costs"
local plugin = require "plugins.pricing.handler"

describe("pricing", function()
  before_each(function()
    -- What the test before counted and did not send.
    costs.flush()
    helpers.reset()
    costs.init()
  end)
  after_each(helpers.reset)

  --- Runs one call and returns what is counted.
  local function call(options)
    local request = helpers.context({ status = options.status, consumer = options.consumer })
    local ctx = request.ctx.soaig
    ctx.route.service, ctx.accepted = ctx.service, not options.refused
    plugin.log({ price = 0.5, currency = "EUR" })
    costs.flush()
    local report = costs.report()
    return report and cjson.decode(report).items[1]
  end

  it("counts a call with its price", function()
    local cost = call({ status = 200, consumer = { id = "c1", name = "ann" } })
    assert.same({ "ann", 0.5, "EUR", 1 }, { cost.consumer, cost.price, cost.currency, cost.calls })
  end)

  it("counts the errors of the client, and the clients that left", function()
    assert.equal(1, call({ status = 404 }).calls)
    assert.equal(2, call({ status = 499 }).calls)
  end)

  it("does not count a failure, nor what the service did not receive", function()
    assert.is_nil(call({ status = 500 }))
    assert.is_nil(call({ status = 504 }))
    assert.is_nil(call({ status = 401, refused = true }))
    assert.is_nil(call({ status = 200, refused = true }))
  end)

  it("refuses a call once the budget is spent, and gives back a failure", function()
    local conf = { price = 1, currency = "EUR" }
    local function run(status)
      local request = helpers.context({ status = status })
      local ctx = request.ctx.soaig
      ctx.route.service = ctx.service
      ctx.route.cost_budgets = { { id = "b1", workspace = "default", currency = "EUR", budget = 2 } }
      plugin.access(conf)
      ctx.accepted = not request.exited
      plugin.log(conf)
      return request
    end
    for _, status in ipairs({ 200, 503, 200 }) do
      assert.is_nil(run(status).exited)
    end
    local refused = run(200)
    assert.equal(429, refused.exited)
    assert.equal("budget_exceeded", cjson.decode(refused.body()).error.code)
    assert.is_true(refused.header["Retry-After"] > 0)
  end)

  describe("of tokens", function()
    local soaig = require "soaig"
    local prices = {
      { provider = "openai", model = "gpt", input = 2, cached_input = 0.2, output = 10 },
      { provider = "orders", model = "gpt", input = 1, output = 5 },
      { model = "claude", input = 3, cache_write = 4, output = 15 },
    }
    local request

    --- Starts a call to a model. Returns what was held for it.
    local function start(options)
      request = helpers.context({ status = options.status })
      local ctx = request.ctx.soaig
      ctx.route.service, ctx.route.cost_budgets = ctx.service, options.budgets
      if options.llm ~= false then
        soaig.llm.start({
          operation = "chat", format = "openai", model = options.model or "gpt", request = options.request or {}, cached = options.cached,
        })
      end
      local conf = { price = options.price or 0, currency = "USD", token_prices = options.prices or prices }
      plugin.access(conf)
      ctx.accepted = not request.exited and not options.cached
      return conf, ctx.cost_hold and ctx.cost_hold.amount
    end

    --- Ends it. Returns the lines of the report, by kind of token.
    local function finish(conf, usage)
      local asked = soaig.llm.call()
      if asked then
        asked.usage, asked.complete = usage, usage ~= nil
      end
      plugin.log(conf)
      costs.flush()
      local report, lines = costs.report(), {}
      for _, item in ipairs(report and cjson.decode(report).items or {}) do
        lines[item.token_type or "calls"] = item.token_type and { item.provider, item.model, item.price, item.tokens } or item.calls
      end
      return lines
    end

    it("follows the consumption that the provider reports", function()
      local lines = finish(start({}), { input = 100, cached_input = 60, cache_write = 10, output = 7 })
      assert.same({
        calls = 1, input = { "orders", "gpt", 1, 30 }, cached_input = { "orders", "gpt", 1, 60 },
        cache_write = { "orders", "gpt", 1, 10 }, output = { "orders", "gpt", 5, 7 },
      }, lines)
    end)

    it("takes the price of the provider that answered", function()
      local conf = start({})
      local ctx = request.ctx.soaig
      ctx.service = { id = "s2", name = "openai", workspace = "default" }
      local lines = finish(conf, { input = 100, cached_input = 60, cache_write = 0, output = 7 })
      assert.same({ "openai", "gpt", 2, 40 }, lines.input)
      assert.same({ "openai", "gpt", 0.2, 60 }, lines.cached_input)
      assert.is_nil(lines.cache_write)
    end)

    it("holds an estimate, without more output than the client asks", function()
      local body = { messages = ("word "):rep(80) }
      local _, held = start({ request = body, price = 1 })
      assert.is_true(math.abs(held - (1 + 100 * 1e-6 + 1000 * 5e-6)) < 1e-12)
      body.max_tokens = 10
      _, held = start({ request = body, model = "claude" })
      assert.is_true(math.abs(held - (100 * 3e-6 + 10 * 15e-6)) < 1e-12)
    end)

    it("counts the estimate of a call that was abandoned, and nothing for a failure", function()
      assert.same({ calls = 1, output = { "orders", "gpt", 5, 1000 } }, finish((start({ status = 504 }))))
      helpers.reset()
      costs.init()
      assert.same({}, finish((start({ status = 502 }))))
      assert.same({ calls = 1 }, finish((start({ status = 400 }))))
    end)

    it("costs nothing when a cache answers, or when the model is not called", function()
      assert.same({}, finish(start({ cached = true }), { input = 5, cached_input = 0, cache_write = 0, output = 5 }))
      assert.same({ calls = 1 }, finish((start({ llm = false }))))
    end)

    it("counts the tokens without a price, and says so once", function()
      local usage = { input = 5, cached_input = 0, cache_write = 0, output = 5 }
      assert.same({ "orders", "", 0, 5 }, finish(start({ model = "new" }), usage).input)
      assert.matches("the tokens of orders/new have no price", request.logs[1].message)
      finish(start({ model = "new" }), usage)
      assert.equal(0, #request.logs)
    end)

    it("does not repeat the names that a client invents", function()
      local lines = finish((start({ model = "invented", status = 499 })))
      assert.equal("", lines.output[2])
      assert.equal(0, #request.logs)
      lines = finish(start({ model = "other", prices = { { input = 7, output = 8 } } }), { input = 1, cached_input = 0, cache_write = 0, output = 1 })
      assert.same({ "orders", "", 7, 1 }, lines.input)
    end)

    it("refuses with an error that the clients of the models understand", function()
      local budgets = { { id = "b1", workspace = "default", currency = "USD", budget = 1 } }
      finish(start({ budgets = budgets }), { input = 1e6, cached_input = 0, cache_write = 0, output = 0 })
      assert.is_nil(request.exited)
      start({ budgets = budgets })
      assert.equal(429, request.exited)
      assert.equal("false", request.header["X-Should-Retry"])
      assert.equal("budget_exceeded", cjson.decode(request.body()).error.code)
    end)
  end)
end)
