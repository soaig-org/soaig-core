local cjson = require "cjson.safe"
local config = require "soaig.config"
local saturation = require "soaig.saturation"
local status = require "soaig.status"

describe("status", function()
  local real_current, real_reload, real_report, load

  before_each(function()
    real_current, real_reload, real_report = config.current, config.reload, saturation.report
    load = { { id = 0, cpu = 0.5, event_loop_lag = 0.001, event_loop_lag_max = 0.02, saturated = false } }
    saturation.report = function() return load end
    status.init("100")
  end)
  after_each(function()
    config.current, config.reload, saturation.report = real_current, real_reload, real_report
    helpers.reset()
  end)

  local function answer(action, options)
    local request = helpers.request(options)
    request.worker = { count = function() return 2 end }
    status[action]()
    return request.exited, cjson.decode(request.body()) or request.body()
  end

  it("is healthy as soon as it runs", function()
    assert.same({ 200, { status = "ok" } }, { answer("health") })
  end)

  it("is ready once configured", function()
    config.current = function() end
    assert.equal(503, (answer("ready")))
    config.current = function() return { version = 7 } end
    assert.same({ 200, { status = "ready", snapshot = 7 } }, { answer("ready") })
  end)

  it("describes the node", function()
    config.current = function() end
    ngx.shared.soaig_metrics:set('soaig_node_requests_total{class="2xx"}', 12)
    local _, document = answer("status", { var = { connections_active = "3" } })
    assert.equal(0, document.snapshot.version)
    assert.equal(2, document.workers)
    assert.equal(3, document.connections_active)
    assert.equal(12, document.requests["2xx"])
    assert.equal(0, document.requests["5xx"])
    assert.is_true(document.shared_memory.soaig_counters < 1)
    assert.is_number(document.started_at)
  end)

  it("is saturated with a full worker, or with many connections", function()
    config.current = function() end
    local function describe_node(connections)
      local _, document = answer("status", { var = { connections_active = connections } })
      return document
    end
    local document = describe_node("79")
    assert.same(load, document.worker_load)
    assert.equal(200, document.connections_limit)
    assert.is_false(document.saturated)
    assert.is_true(describe_node("80").saturated)
    load[1].saturated = true
    assert.is_true(describe_node("1").saturated)
  end)

  it("names the consumers to the agent only", function()
    config.current = function() end
    local _, public = answer("status")
    assert.is_nil(public.activity)
    local _, private = answer("report")
    assert.same({
      services = {}, consumers = {}, findings = { counts = {}, countries = {}, rules = {}, requests = {} }, bans = {}, budgets = {},
      missing_secrets = {}, certificates = {},
    }, private.activity)
  end)

  it("adds what the plugins report, unless the gateway says it itself", function()
    config.current = function() end
    local plugins = require "soaig.plugins"
    local reports = plugins.reports
    plugins.reports = function() return { countries = { { country = "FR" } }, bans = { "mine" } } end
    local _, private = answer("report")
    plugins.reports = reports
    assert.same({ { country = "FR" } }, private.activity.countries)
    assert.same({}, private.activity.bans)
  end)

  it("gives the costs to the agent, once", function()
    local costs = require "soaig.costs"
    costs.init()
    local request = helpers.request()
    status.costs()
    assert.equal(204, request.exited)
    costs.record({ id = "r", name = "r", workspace = "shop", service = { name = "s" } }, nil, 1, "EUR")
    costs.flush()
    status.costs()
    assert.equal(1, cjson.decode(request.body()).items[1].calls)
    request = helpers.request({ var = { arg_version = request.header["X-Version"] } })
    status.costs()
    assert.equal(204, request.exited)
    config.current = function() return { cost_budgets = { { id = "b1" } } } end
    status.costs()
    assert.is_true(cjson.decode(request.body()).budgets)
  end)

  it("reads what is spent of the budgets", function()
    local request = helpers.request({ body = '{"month":"2026-12","spent":{"b1":3}}' })
    status.cost_budgets()
    assert.equal(204, request.exited)
    request = helpers.request({ body = "[" })
    status.cost_budgets()
    assert.equal(400, request.exited)
  end)

  it("exchanges what is watched for the requests", function()
    local live = require "soaig.live"
    local request = helpers.request({ body = "[" })
    status.live()
    assert.equal(400, request.exited)
    request = helpers.request({ body = '[{"id":"all"}]' })
    status.live()
    assert.equal(204, request.exited)
    live.refresh()
    for _ = 1, 51 do
      live.record(helpers.context().ctx.soaig)
    end
    request = helpers.request({ body = '[{"id":"all"}]' })
    status.live()
    local answered = cjson.decode(request.body())
    assert.equal(50, #answered.requests)
    assert.same({ all = 1 }, answered.skipped)
    helpers.reset()
    live.refresh()
  end)

  it("exposes metrics", function()
    ngx.shared.soaig_control:set("applied_version", 7)
    local targets = { { host = "a", port = 80 }, { host = "b", port = 80, down = true } }
    config.current = function() return { version = 8, checked_upstreams = { { id = "1", name = "u", targets = targets } } } end
    local _, text = answer("metrics")
    assert.matches("soaig_node_snapshot_version 7\n", text)
    assert.matches('soaig_target_healthy{upstream="u",target="a:80"} 1\n', text)
    assert.matches('soaig_target_healthy{upstream="u",target="b:80"} 0\n', text)
    assert.matches("soaig_node_connections_limit 200\n", text)
    assert.matches('soaig_worker_cpu_ratio{worker="0"} 0.500000\n', text)
    assert.matches('soaig_worker_event_loop_lag_seconds{worker="0"} 0.001000\n', text)
    assert.matches('soaig_worker_event_loop_lag_max_seconds{worker="0"} 0.020000\n', text)
    assert.matches('soaig_worker_saturated{worker="0"} 0\n', text)
  end)

  it("reloads", function()
    config.reload = function() return { version = 8 } end
    assert.equal(405, (answer("reload")))
    assert.same({ 200, { version = 8 } }, { answer("reload", { method = "POST" }) })
    config.reload = function() return nil, "bad file" end
    assert.same({ 422, { error = "bad file" } }, { answer("reload", { method = "POST" }) })
    config.reload = function() return nil, "too slow", true end
    assert.same({ 503, { error = "too slow" } }, { answer("reload", { method = "POST" }) })
  end)
end)
