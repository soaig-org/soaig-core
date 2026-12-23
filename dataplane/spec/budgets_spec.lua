local counters = require "soaig.counters"
local redis = require "soaig.redis"

describe("budgets", function()
  local budgets, now, snapshot

  before_each(function()
    helpers.reset()
    now = 1798545600 -- 2026-12-29 12:00 UTC
    helpers.request().time = function() return now end
    budgets = helpers.fresh("soaig.budgets")
    snapshot = {
      consumers = { c1 = { name = "ann", workspace = "shop" }, c2 = { name = "bob", workspace = "shop" } },
      plugins = { p1 = { budgets = { { window = "day", tokens = 100 } }, shared = true } },
    }
  end)
  after_each(function()
    redis.init()
    helpers.reset()
  end)

  local function use(options)
    local entry = {
      plugin = "p1", consumer = "c1", index = 1, window = "day", resets_at = 1798588800, last_used_at = now,
    }
    for name, value in pairs(options or {}) do
      entry[name] = value
    end
    local counter = entry.plugin .. ":" .. entry.consumer
    counters.add(counter, entry.used or 0, 3600)
    entry.used = nil
    budgets.track(counter, entry)
  end

  local function report()
    budgets.flush()
    return budgets.report(snapshot)
  end

  it("joins the counters and the limits, both current", function()
    use({ used = 30 })
    report()
    counters.add("p1:c1", 12, 3600)
    snapshot.plugins.p1.budgets[1].tokens = 200
    assert.same({ {
      workspace = "shop", consumer = "ann", plugin_id = "p1", window = "day", limit = 200, used = 42,
      resets_at = 1798588800, shared = false, last_used_at = now,
    } }, report())
  end)

  it("tells when gateways count together", function()
    use()
    redis.init("redis://valkey")
    assert.is_true(report()[1].shared)
    snapshot.plugins.p1.shared = false
    assert.is_false(report()[1].shared)
  end)

  it("never shows less than nothing", function()
    use({ used = -5 })
    assert.equal(0, report()[1].used)
  end)

  it("forgets what left the configuration", function()
    use()
    assert.equal(1, #report())
    snapshot.plugins.p1.budgets[1].window = "month"
    assert.equal(0, #report())
    snapshot.plugins.p1.budgets = {}
    assert.equal(0, #report())
    snapshot.plugins.p1 = nil
    assert.equal(0, #report())
    snapshot.consumers = {}
    assert.equal(0, #report())
  end)

  it("ignores a window that is over", function()
    use({ resets_at = now })
    assert.equal(0, #report())
  end)

  it("reports the budgets that are the closest to their limit", function()
    for i = 1, 2100 do
      local id = "n" .. i
      snapshot.consumers[id] = { name = id, workspace = "shop" }
      use({ consumer = id, used = i })
    end
    local found = report()
    assert.same({ 2000, "n2100", "n101" }, { #found, found[1].consumer, found[2000].consumer })
  end)

  it("is an empty list without configuration", function()
    assert.equal("[]", require("cjson").encode(budgets.report()))
  end)

  it("flushes on a timer", function()
    budgets.init_worker()
    use()
    ngx.timer.callback()
    assert.equal(1, #budgets.report(snapshot))
  end)
end)
