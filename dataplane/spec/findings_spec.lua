local cjson = require "cjson.safe"

describe("findings", function()
  local findings, now, snapshot

  before_each(function()
    helpers.reset()
    now = 100 * 3600
    helpers.request().time = function() return now end
    findings = helpers.fresh("soaig.findings")
    snapshot = { routes = {
      { id = "r1", name = "orders", workspace = "shop" },
      { id = "r2", name = "stock", workspace = "shop" },
    } }
  end)
  after_each(helpers.reset)

  local SQL = { id = 942100, message = "SQL", fields = { "ARGS:a", "ARGS:b" } }

  local function record(options)
    local entry = {
      route = "r1", plugin = "p1", finding = "attack", refused = false, score = 5, rules = { SQL },
      request = { request_id = "42", method = "GET", path = "/orders", client = "192.0.2.1", consumer = "mobile" },
    }
    for name, value in pairs(options or {}) do
      entry[name] = value
    end
    findings.record(entry)
  end

  local function report()
    findings.flush()
    return findings.report(snapshot)
  end

  it("describes a suspicious request", function()
    record()
    assert.same({
      counts = { { workspace = "shop", route = "orders", at = now, finding = "attack", refused = false, requests = 1 } },
      countries = {},
      rules = { {
        workspace = "shop", route = "orders", plugin_id = "p1", id = 942100, message = "SQL", field = "ARGS:a",
        requests = 1, last_seen_at = now,
      } },
      requests = { {
        workspace = "shop", route = "orders", plugin_id = "p1", at = now, finding = "attack", refused = false, score = 5,
        rules = { SQL }, request_id = "42", method = "GET", path = "/orders", client = "192.0.2.1", consumer = "mobile",
      } },
    }, report())
  end)

  it("only counts a finding without rules", function()
    findings.record({ route = "r1", plugin = "p1", finding = "failed", refused = true })
    local found = report()
    assert.same({ "failed", true, 1 }, { found.counts[1].finding, found.counts[1].refused, found.counts[1].requests })
    assert.same({ {}, {} }, { found.rules, found.requests })
  end)

  it("counts by hour, for a day", function()
    record()
    report()
    now = now + 3600
    record()
    record({ rules = { SQL, { name = "coupon", fields = {} } } })
    local found = report()
    assert.same({ { now, 2 }, { now - 3600, 1 } }, {
      { found.counts[1].at, found.counts[1].requests }, { found.counts[2].at, found.counts[2].requests },
    })
    -- The rules that matched the most come first.
    assert.same({ 942100, 3 }, { found.rules[1].id, found.rules[1].requests })
    assert.same({ "coupon", 1 }, { found.rules[2].name, found.rules[2].requests })
    now = now + 23 * 3600
    found = report()
    assert.same({ 1, 2 }, { #found.counts, found.rules[1].requests })
  end)

  it("counts by country, for a day", function()
    record({ country = "FR" })
    findings.flush()
    now = now + 3600
    record({ country = "FR" })
    record({ country = "FR", refused = true })
    record({ country = "BR", rules = false })
    record({ country = "BR", rules = false })
    record({ country = "BR", rules = false })
    record({ route = "gone", country = "US" })
    record()
    local function described()
      local lines = {}
      for i, item in ipairs(report().countries) do
        lines[i] = table.concat({ item.workspace, item.route, item.country, item.finding, tostring(item.refused), item.requests }, " ")
      end
      return lines
    end
    assert.same({ "shop orders BR attack false 3", "shop orders FR attack false 2", "shop orders FR attack true 1" }, described())
    assert.equal("FR", report().requests[3].country)
    now = now + 23 * 3600
    assert.equal(3, #described())
    now = now + 3600
    assert.same({}, described())
  end)

  it("keeps the latest requests of each route", function()
    record({ route = "r2" })
    for i = 1, 50 do
      now = now + 1
      record({ score = i })
      if i % 15 == 0 then
        findings.flush()
      end
    end
    local requests = report().requests
    assert.equal(21, #requests)
    assert.same({ 50, 31, "stock" }, { requests[1].score, requests[20].score, requests[21].route })
  end)

  -- PostgreSQL refuses a NUL in a JSON document: the gateway would seem offline.
  it("removes the control characters that a client sent", function()
    record({ rules = { { id = 1, fields = { "ARGS:a\0b" } } }, request = { path = "/a\0" .. ("b"):rep(300) } })
    local found = report()
    assert.is_nil(cjson.encode(found):find("\\u0000", 1, true))
    assert.equal("ARGS:a?b", found.rules[1].field)
    assert.equal(200, #found.requests[1].path)
  end)

  it("forgets a route that was deleted", function()
    record()
    snapshot.routes = {}
    assert.same({ counts = {}, countries = {}, rules = {}, requests = {} }, report())
  end)

  it("limits the size of the report", function()
    local matched, fields = {}, {}
    for i = 1, 5 do
      fields[i] = ("f"):rep(100)
    end
    for i = 1, 30 do
      matched[i] = { id = i, message = ("m"):rep(100), fields = fields }
    end
    for i = 1, 1100 do
      local id = "n" .. i
      snapshot.routes[i] = { id = id, name = id, workspace = "shop" }
      -- Only long rules, more than the report keeps: its size never depends on which ones it keeps.
      record({ route = id, country = "FR", rules = i <= 110 and matched })
    end
    local found = report()
    assert.same({ 1000, 1000, 1000 }, { #found.counts, #found.countries, #found.rules })
    assert.is_true(#found.requests > 0)
    -- The agent refuses a status over 3 MiB, which also holds the activity and the budgets.
    assert.is_true(#cjson.encode(found) < 1024 * 1024)
  end)

  it("is empty without configuration", function()
    assert.equal(4, select(2, cjson.encode(findings.report()):gsub("%[%]", "")))
  end)

  it("flushes on a timer", function()
    findings.init_worker()
    record()
    ngx.timer.callback()
    assert.equal(1, #findings.report(snapshot).requests)
  end)
end)
