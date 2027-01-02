local cjson = require "cjson.safe"

describe("live requests", function()
  local live = require "soaig.live"
  local clock = { value = 1000 }

  before_each(function()
    helpers.reset()
    live.refresh()
  end)

  after_each(function()
    helpers.reset()
    live.refresh()
  end)

  local function watch(list)
    local requests, skipped = live.exchange(cjson.encode(list))
    live.refresh()
    return requests, skipped
  end

  local function answer(options)
    options = options or {}
    local request = helpers.context({ path = options.path or "/orders/42", method = "POST", consumer = { name = "ann" }, status = 201,
      var = { host = "api.test", request_id = "abc", request_time = "0.012" } })
    request.time = function() return clock.value end
    local ctx = request.ctx.soaig
    ctx.route = { name = options.route or "orders", workspace = options.workspace or "shop" }
    ctx.service = { name = "sales" }
    ctx.annotations = { country = "FR", secret = "x" }
    if options.unknown then
      ctx.route = nil
    end
    live.record(ctx)
  end

  it("captures nothing when nobody watches", function()
    answer()
    live.refresh()
    answer()
    assert.same({}, (watch({})))
  end)

  it("describes a request without what may be secret", function()
    watch({ { id = "all" } })
    answer()
    local requests = watch({ { id = "all" } })
    assert.equal(1, #requests)
    local request = cjson.decode(requests[1])
    assert.same({
      started_at = 0, duration = 0.012, request_id = "abc", client = "192.0.2.1", country = "FR", method = "POST", host = "api.test",
      path = "/orders/42", status = 201, workspace = "shop", service = "sales", route = "orders", consumer = "ann",
    }, request)
    assert.same({}, (watch({ { id = "all" } })))
  end)

  it("cuts a long path", function()
    watch({ { id = "all" } })
    answer({ path = "/" .. ("a"):rep(1000) })
    assert.equal(300, #cjson.decode(watch({ { id = "all" } })[1]).path)
  end)

  it("follows the filters", function()
    local function captured(filter)
      filter.id = "one"
      watch({ filter })
      answer()
      answer({ route = "returns" })
      answer({ workspace = "bank" })
      answer({ unknown = true })
      return #watch({})
    end
    assert.equal(4, captured({}))
    assert.equal(2, captured({ workspaces = { shop = true } }))
    assert.equal(1, captured({ workspaces = { shop = true }, route = "returns" }))
    assert.equal(2, captured({ workspaces = { shop = true }, service = "sales" }))
    assert.equal(0, captured({ workspaces = { shop = true }, service = "other" }))
  end)

  it("leaves out a request that the gateway did not read", function()
    watch({ { id = "all" } })
    live.record(nil)
    live.record({})
    assert.same({}, (watch({})))
  end)

  it("keeps a part of many requests, and tells how many are missing", function()
    local both = { { id = "all" }, { id = "bank", workspaces = { bank = true } } }
    watch(both)
    for _ = 1, 60 do
      answer()
    end
    -- The first watch has enough of them, not the second one.
    answer({ workspace = "bank" })
    local requests, skipped = watch(both)
    assert.equal(51, #requests)
    assert.same({ all = 11 }, skipped)
    clock.value = clock.value + 1
    answer()
    requests, skipped = watch(both)
    assert.equal(1, #requests)
    assert.same({}, skipped)
  end)

  it("forgets what nobody came to take", function()
    watch({ { id = "all" } })
    answer()
    ngx.shared.soaig_live:delete("watches") -- as after a few seconds
    assert.same({}, (watch({ { id = "all" } })))
  end)

  it("refuses what is not a list", function()
    assert.is_nil(live.exchange("["))
    assert.is_nil(live.exchange(nil))
  end)
end)
