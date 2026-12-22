local cjson = require "cjson.safe"

describe("activity", function()
  local activity, now, snapshot, orders, stock

  before_each(function()
    helpers.reset()
    now = 6000
    helpers.request().time = function() return now end
    activity = helpers.fresh("soaig.activity")
    orders = { id = "s1", name = "orders", workspace = "shop" }
    stock = { id = "s2", name = "stock", workspace = "shop" }
    snapshot = {
      services = { s1 = orders, s2 = stock },
      consumers = { c1 = { id = "c1", name = "mobile", workspace = "shop" } },
    }
  end)
  after_each(helpers.reset)

  local function answer(service, ...)
    for _, status in ipairs({ ... }) do
      activity.record(service, nil, status)
    end
    activity.flush()
  end

  it("counts the answers of a service", function()
    answer(orders, 200, 404, 502)
    answer(orders, 503)
    assert.same({
      { workspace = "shop", name = "orders", requests = 4, errors = 2, last_error_status = 503 },
    }, activity.report(snapshot).services)
  end)

  it("forgets the answers after two minutes", function()
    answer(orders, 500)
    now = now + 60
    answer(orders, 200)
    assert.equal(2, activity.report(snapshot).services[1].requests)
    now = now + 60
    local service = activity.report(snapshot).services[1]
    assert.same({ 1, 0 }, { service.requests, service.errors })
    assert.is_nil(service.last_error_status)
    now = now + 60
    assert.same({}, activity.report(snapshot).services)
  end)

  it("knows a service without traffic by its health checks", function()
    stock.checked, stock.distinct_targets = true, { { host = "a", down = true }, { host = "b" } }
    assert.same({
      { workspace = "shop", name = "stock", requests = 0, errors = 0, targets = 2, unhealthy_targets = 1 },
    }, activity.report(snapshot).services)
  end)

  it("names the consumers of each service", function()
    activity.record(orders, snapshot.consumers.c1, 200)
    activity.record(orders, snapshot.consumers.c1, 200)
    activity.record(orders, { id = "deleted" }, 200)
    activity.record({ id = "deleted" }, snapshot.consumers.c1, 200)
    activity.flush()
    assert.same({
      { workspace = "shop", name = "mobile", service = "orders", last_seen_at = 6000 },
    }, activity.report(snapshot).consumers)
  end)

  it("limits the size of the report", function()
    for i = 1, 2001 do
      local id = "n" .. i
      snapshot.services[id] = { id = id, name = id, workspace = "shop" }
      snapshot.consumers[id] = { id = id, name = id, workspace = "shop" }
      activity.record(snapshot.services[id], snapshot.consumers[id], 200)
    end
    activity.flush()
    local report = activity.report(snapshot)
    assert.same({ 2000, 2000 }, { #report.services, #report.consumers })
  end)

  it("is empty without configuration", function()
    local report = activity.report()
    assert.same({ "[]", "[]" }, { cjson.encode(report.services), cjson.encode(report.consumers) })
  end)

  it("flushes on a timer", function()
    activity.init_worker()
    activity.record(orders, nil, 200)
    ngx.timer.callback()
    assert.equal(1, #activity.report(snapshot).services)
  end)
end)
