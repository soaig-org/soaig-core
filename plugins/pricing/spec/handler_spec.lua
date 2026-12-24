local cjson = require "cjson.safe"
local costs = require "soaig.costs"
local plugin = require "plugins.pricing.handler"

describe("pricing", function()
  before_each(function()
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
end)
