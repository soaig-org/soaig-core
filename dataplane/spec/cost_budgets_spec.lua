local cjson = require "cjson.safe"

describe("cost_budgets", function()
  local budgets, costs, request
  local time = 1798545600 -- 2026-12-29 12:00 UTC

  local function route(service, id)
    return { id = id or "r1", name = "read", workspace = "shop", service = { id = service or "s1", name = "orders" } }
  end

  local function budget(changes)
    local all = { id = "b1", workspace = "shop", currency = "EUR", budget = 1 }
    for key, value in pairs(changes or {}) do
      all[key] = value
    end
    return all
  end

  before_each(function()
    helpers.reset()
    time = 1798545600
    request = helpers.request()
    request.time = function() return time end
    budgets = helpers.fresh("soaig.cost_budgets")
    costs = helpers.fresh("soaig.costs")
    costs.init()
  end)
  after_each(helpers.reset)

  local function context(list, consumer)
    local called = route()
    called.cost_budgets = budgets.of_route(list, called)
    return { route = called, consumer = consumer }
  end

  --- Runs a call that the costs count. Returns whether it passed.
  local function call(list, price, consumer, currency)
    local ctx = context(list, consumer)
    if not budgets.hold(ctx, price, currency or "EUR") then
      return false
    end
    costs.record(ctx.route, ctx.consumer, price, currency or "EUR")
    budgets.settle(ctx, price)
    return true
  end

  --- Answers as the control plane does.
  local function answer(spent, month)
    return budgets.receive(cjson.encode({ month = month or "2026-12", spent = spent }))
  end

  it("finds the budgets that cover a route", function()
    local all = {
      budget(), budget({ id = "service", service = "s1" }), budget({ id = "route", service = "s1", route = "r1" }),
      budget({ id = "other", workspace = "bank" }),
    }
    local function ids(called)
      local found = {}
      for i, item in ipairs(budgets.of_route(all, called) or {}) do
        found[i] = item.id
      end
      return found
    end
    assert.same({ "b1", "service", "route" }, ids(route()))
    assert.same({ "b1", "service" }, ids(route("s1", "r2")))
    assert.same({ "b1" }, ids(route("s2")))
    assert.is_nil(budgets.of_route(nil, route()))
  end)

  it("refuses the calls once the budget is spent, until the next month", function()
    local list = { budget() }
    for _ = 1, 10 do
      assert.is_true(call(list, 0.1))
    end
    local held, reset = budgets.hold(context(list), 0.1, "EUR")
    assert.is_nil(held)
    assert.equal(2.5 * 86400, reset)
    assert.is_false(call(list, 0))
    time = time + reset
    assert.is_true(call(list, 0.1))
  end)

  it("lets calls pass without a budget", function()
    assert.is_true(call(nil, 5))
  end)

  it("sees the calls that run", function()
    local list = { budget() }
    local running = context(list)
    assert.is_true(budgets.hold(running, 1, "EUR"))
    assert.is_false(call(list, 1))
    budgets.release(running)
    budgets.release(running)
    assert.is_true(call(list, 1))
    assert.is_false(call(list, 1))
  end)

  it("gives back what the other budgets held for a refused call", function()
    local list = { budget({ budget = 3 }), budget({ id = "small", budget = 1 }) }
    assert.is_true(call(list, 1))
    assert.is_false(call(list, 1))
    assert.is_true(call({ list[1] }, 1))
    assert.is_true(call({ list[1] }, 1))
    assert.is_false(call({ list[1] }, 1))
  end)

  it("only adds the calls of its consumer, and of its currency", function()
    local list = { budget({ consumer = "ann" }) }
    assert.is_true(call(list, 9))
    assert.is_true(call(list, 9, { id = "bob", name = "bob" }))
    assert.is_true(call(list, 9, { id = "ann", name = "ann" }, "USD"))
    assert.is_true(call(list, 9, { id = "ann", name = "ann" }))
    assert.is_false(call(list, 9, { id = "ann", name = "ann" }, "USD"))
    assert.is_true(call(list, 9))
  end)

  it("puts what a call cost in place of its estimate", function()
    local list = { budget() }
    local function spend(estimate, cost)
      local ctx = context(list)
      local held = budgets.hold(ctx, estimate, "EUR")
      budgets.settle(ctx, cost)
      return held or false
    end
    assert.is_true(spend(0.9, 0.1))
    assert.is_true(spend(0, 0.8)) -- nothing was expected
    assert.is_true(spend(0.5, 0.1))
    assert.is_false(spend(0.1, 0))
  end)

  describe("of each consumer", function()
    local ann, bob = { id = "c1", name = "ann" }, { id = "c2", name = "bob" }

    local function read(changes)
      return budgets.read({ consumer_cost_budgets = { budget(changes) } })
    end

    it("stop the one that spent its own", function()
      local list = read()
      assert.is_true(call(list, 1, ann))
      assert.is_false(call(list, 1, ann))
      assert.is_true(call(list, 1, bob))
      assert.is_true(call(list, 1))
      assert.is_false(call(list, 1)) -- the calls without consumer share one
    end)

    it("leave out the ones that have another", function()
      local list = read({ except = { "c1" } })
      assert.is_true(call(list, 5, ann))
      assert.is_true(call(list, 5, ann))
      assert.is_true(call(list, 5, bob))
      assert.is_false(call(list, 5, bob))
    end)

    it("add to the budget of all of them", function()
      local list = budgets.read({ cost_budgets = { budget({ id = "all", budget = 2 }) }, consumer_cost_budgets = { budget() } })
      assert.is_true(call(list, 1, ann))
      assert.is_true(call(list, 1, bob))
      assert.is_false(call(list, 1, { id = "c3", name = "cid" }))
    end)

    it("know what the other gateways spent", function()
      local list = read({ budget = 10 })
      assert.is_true(call(list, 2, ann))
      costs.flush()
      costs.report(nil, list)
      assert.is_true(call(list, 2, ann))
      assert.is_true(answer({ ["b1/ann"] = 7, ["b1/bob"] = 10 })) -- with the 2 of the report
      assert.is_false(call(list, 1, bob))
      assert.is_true(call(list, 2, ann)) -- 9 are spent
      assert.is_false(call(list, 2, ann) and call(list, 2, ann)) -- 11
    end)
  end)

  it("reads nothing where there is no budget", function()
    assert.is_nil(budgets.read({}))
  end)

  it("adds what the other gateways spent", function()
    local list = { budget({ budget = 10 }) }
    assert.is_true(call(list, 2))
    costs.flush()
    local _, version = costs.report(nil, list)
    assert.is_true(call(list, 2)) -- while the control plane answers
    assert.is_true(answer({ b1 = 7 })) -- with the 2 of the report
    assert.is_true(call(list, 2)) -- 9 are spent
    assert.is_false(call(list, 2)) -- 11
    costs.flush()
    assert.is_string(costs.report(version, list))
    answer({ b1 = 9 })
    assert.is_true(call(list, 1))
    assert.is_false(call(list, 1))
  end)

  it("knows what was spent before the budget existed", function()
    assert.is_true(call(nil, 5))
    costs.flush()
    local list = { budget({ budget = 5 }) }
    costs.report(nil, list)
    answer({ b1 = 5 })
    assert.is_false(call(list, 1))
  end)

  it("asks what is spent even when it has nothing to say", function()
    local list = { budget() }
    local report, version = costs.report("", list)
    report = cjson.decode(report)
    assert.same({ 0, {}, true }, { report.sequence, report.items, report.budgets })
    assert.is_nil(version)
    call(list, 1)
    costs.flush()
    report, version = costs.report(nil, list)
    assert.is_true(cjson.decode(report).budgets)
    report = costs.report(version, list)
    assert.equal(0, cjson.decode(report).sequence)
    assert.is_nil(costs.report(version))
  end)

  it("keeps the answers of each month apart", function()
    local list = { budget() }
    answer({ b1 = 1 }, "2026-11")
    assert.is_true(call(list, 0.5))
  end)

  it("refuses an answer that it cannot read", function()
    assert.is_false(budgets.receive(nil))
    assert.is_false(budgets.receive("7"))
    assert.is_false(budgets.receive("{}"))
  end)

  it("lets calls pass when the memory is full", function()
    request.shared = { soaig_costs = {
      incr = function() return nil, "not found" end,
      safe_add = function() return nil, "no memory" end,
      get = function() end,
    } }
    assert.is_true(call({ budget() }, 5))
    assert.is_truthy(request.logs[1].message:find("a budget is not followed: no memory", 1, true))
    request.shared = nil
  end)
end)
