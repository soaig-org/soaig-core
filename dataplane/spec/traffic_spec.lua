describe("traffic", function()
  local traffic, now

  before_each(function()
    helpers.reset()
    now = 6000
    helpers.request().time = function() return now end
    traffic = helpers.fresh("soaig.traffic")
  end)
  after_each(helpers.reset)

  local function count(workspace, ...)
    for _, country in ipairs({ ... }) do
      traffic.count_country(workspace, country)
    end
    traffic.flush()
  end

  it("counts the requests of each country by workspace", function()
    count("shop", "FR", "US", "US")
    count("shop", "US", "FR", "US")
    count("bank", "FR")
    assert.same({
      { workspace = "shop", country = "US", requests = 4 },
      { workspace = "shop", country = "FR", requests = 2 },
      { workspace = "bank", country = "FR", requests = 1 },
    }, traffic.report())
  end)

  it("forgets the requests after an hour", function()
    count("shop", "FR")
    now = now + 3000
    count("shop", "FR")
    assert.equal(2, traffic.report()[1].requests)
    now = now + 600
    assert.equal(1, traffic.report()[1].requests)
    now = now + 3000
    assert.same({}, traffic.report())
  end)

  it("ignores what is not the code of a country", function()
    count("shop", "France", "fr", "")
    assert.same({}, traffic.report())
  end)

  it("limits the size of the report", function()
    for i = 1, 2001 do
      traffic.count_country("w" .. i, "FR")
    end
    traffic.flush()
    assert.equal(2000, #traffic.report())
  end)

  it("is an empty list without traffic", function()
    assert.equal("[]", require("cjson").encode(traffic.report()))
  end)

  it("flushes on a timer", function()
    traffic.init_worker()
    traffic.count_country("shop", "FR")
    ngx.timer.callback()
    assert.equal(1, #traffic.report())
  end)
end)
