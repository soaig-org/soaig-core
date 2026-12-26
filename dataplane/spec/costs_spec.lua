local cjson = require "cjson.safe"
local file = require "soaig.file"

describe("costs", function()
  local costs, request, execute
  local route = { id = "r1", name = "orders-read", workspace = "shop", service = { name = "orders" } }

  local function at(time)
    request = helpers.request()
    request.time = function() return time end
    request.worker = { count = function() return 2 end }
  end

  before_each(function()
    helpers.reset()
    execute = os.execute
    at(1798545600) -- 2026-12-29 12:00 UTC
    costs = helpers.fresh("soaig.costs")
    costs.init()
  end)
  after_each(function()
    rawset(os, "execute", execute)
    helpers.reset()
  end)

  local function items()
    costs.flush()
    local found = {}
    for _, item in ipairs(cjson.decode((costs.report())).items) do
      found[item.month .. " " .. item.consumer .. " " .. item.price .. " " .. item.currency] = item.calls
    end
    return found
  end

  it("adds the calls by consumer and by price", function()
    for _ = 1, 3 do
      costs.record(route, { id = "c1", name = "ann" }, 0.002, "EUR")
    end
    costs.record(route, { id = "c1", name = "ann" }, 0.00001, "EUR")
    costs.record(route, nil, 0.002, "USD")
    assert.same({ ["2026-12 ann 0.002 EUR"] = 3, ["2026-12 ann 1e-05 EUR"] = 1, ["2026-12  0.002 USD"] = 1 }, items())
    costs.record(route, { id = "c1", name = "ann" }, 0.002, "EUR")
    assert.equal(4, items()["2026-12 ann 0.002 EUR"])
  end)

  it("names what was called", function()
    costs.record(route, { id = "c1", name = "ann" }, 0.002, "EUR")
    costs.flush()
    assert.same({
      month = "2026-12", workspace = "shop", service = "orders", route = "orders-read", consumer = "ann", price = 0.002,
      currency = "EUR", calls = 1,
    }, cjson.decode((costs.report())).items[1])
  end)

  it("adds the tokens of a model beside its calls", function()
    local tokens = {
      { provider = "openai", model = "gpt-5", kind = "input", price = 1.25, count = 2000 },
      { provider = "openai", model = "", kind = "output", price = 10, count = 100 },
    }
    assert.is_true(math.abs(costs.record(route, nil, 0.5, "USD", tokens) - 0.5035) < 1e-12)
    costs.record(route, nil, 0.5, "USD", tokens)
    costs.flush()
    local found = {}
    for _, item in ipairs(cjson.decode((costs.report())).items) do
      found[item.token_type or "calls"] = item
    end
    assert.equal(2, found.calls.calls)
    assert.same({
      month = "2026-12", workspace = "shop", service = "orders", route = "orders-read", consumer = "", price = 1.25,
      currency = "USD", provider = "openai", model = "gpt-5", token_type = "input", tokens = 4000,
    }, found.input)
    assert.same({ "", 200 }, { found.output.model, found.output.tokens })
  end)

  it("starts again with the month", function()
    costs.record(route, nil, 1, "EUR")
    costs.flush()
    at(1798761600) -- 2027-01-01 00:00 UTC
    costs.record(route, nil, 1, "EUR")
    assert.same({ ["2026-12  1 EUR"] = 1, ["2027-01  1 EUR"] = 1 }, items())
  end)

  it("says nothing without a call, or when nothing is new", function()
    costs.flush()
    assert.is_nil(costs.report())
    costs.record(route, nil, 1, "EUR")
    costs.flush()
    local report, version = costs.report()
    local document = cjson.decode(report)
    assert.equal(version, document.run .. "." .. document.sequence)
    costs.flush()
    assert.is_nil(costs.report(version))
    costs.record(route, nil, 1, "EUR")
    costs.flush()
    assert.is_string(costs.report(version))
  end)

  it("keeps its name when nginx reads its configuration again", function()
    costs.record(route, nil, 1, "EUR")
    costs.flush()
    local _, version = costs.report()
    costs.init()
    assert.is_nil(costs.report(version))
  end)

  it("joins the workers that start a total together", function()
    local real = ngx.shared.soaig_costs
    costs.record(route, nil, 1, "EUR")
    local missed = false
    request.shared = { soaig_costs = {
      incr = function(_, key, ...)
        if not missed then
          missed = true
          real:set(key, 5)
          return nil, "not found"
        end
        return real:incr(key, ...)
      end,
      safe_add = function(_, ...) return real:safe_add(...) end,
    } }
    costs.flush()
    request.shared = nil
    assert.same({ ["2026-12  1 EUR"] = 6 }, items())
  end)

  it("tells what it cannot count, and forgets nothing else", function()
    for i = 1, 20000 do
      costs.record({ id = i, name = "r" .. i, workspace = "shop", service = route.service }, nil, 1, "EUR")
    end
    costs.flush()
    assert.is_truthy(request.logs[1].message:find("missing from the costs: no memory", 1, true))
    assert.equal(20000 - #request.logs, #cjson.decode((costs.report())).items)
  end)

  describe("when the gateway stops", function()
    local folder

    before_each(function()
      folder = os.tmpname()
      os.remove(folder)
      execute("mkdir " .. folder)
    end)
    after_each(function() execute("rm -r " .. folder) end)

    it("leaves the counts of every worker to the agent, and waits for it", function()
      local left
      rawset(os, "execute", function()
        local name = file.glob(folder .. "/costs-*.json")[1]
        left = cjson.decode((file.read(name)))
        os.remove(name)
      end)
      costs.record(route, nil, 1, "EUR")
      costs.exit_worker(folder)
      assert.is_nil(left)
      costs.record(route, nil, 1, "EUR")
      costs.exit_worker(folder)
      assert.equal(2, left.items[1].calls)
    end)

    it("does not wait for ever", function()
      local waits = 0
      rawset(os, "execute", function() waits = waits + 1 end)
      costs.record(route, nil, 1, "EUR")
      costs.exit_worker(folder)
      costs.exit_worker(folder)
      assert.equal(30, waits)
      assert.equal(1, #file.glob(folder .. "/costs-*.json"))
    end)

    it("leaves nothing without a call, without an agent or without a disk", function()
      costs.exit_worker(folder)
      costs.exit_worker(folder)
      costs.record(route, nil, 1, "EUR")
      costs.exit_worker()
      costs.exit_worker()
      assert.equal(0, #request.logs)
      costs.exit_worker("/none")
      costs.exit_worker("/none")
      assert.is_truthy(request.logs[1].message:find("the last costs are lost", 1, true))
      assert.equal(0, #file.glob(folder .. "/*"))
    end)
  end)
end)
