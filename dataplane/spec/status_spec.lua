local cjson = require "cjson.safe"
local config = require "soaig.config"
local status = require "soaig.status"

describe("status", function()
  local real_current, real_reload

  before_each(function()
    real_current, real_reload = config.current, config.reload
    status.init()
  end)
  after_each(function()
    config.current, config.reload = real_current, real_reload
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

  it("names the consumers to the agent only", function()
    config.current = function() end
    local _, public = answer("status")
    assert.is_nil(public.activity)
    local _, private = answer("report")
    assert.same({
      services = {}, consumers = {}, findings = { counts = {}, rules = {}, requests = {} },
    }, private.activity)
  end)

  it("exposes metrics", function()
    ngx.shared.soaig_control:set("applied_version", 7)
    local targets = { { host = "a", port = 80 }, { host = "b", port = 80, down = true } }
    config.current = function() return { version = 8, checked_upstreams = { { id = "1", name = "u", targets = targets } } } end
    local _, text = answer("metrics")
    assert.matches("soaig_node_snapshot_version 7\n", text)
    assert.matches('soaig_target_healthy{upstream="u",target="a:80"} 1\n', text)
    assert.matches('soaig_target_healthy{upstream="u",target="b:80"} 0\n', text)
  end)

  it("reloads", function()
    config.reload = function() return { version = 8 } end
    assert.equal(405, (answer("reload")))
    assert.same({ 200, { version = 8 } }, { answer("reload", { method = "POST" }) })
    config.reload = function() return nil, "bad file" end
    assert.same({ 422, { error = "bad file" } }, { answer("reload", { method = "POST" }) })
  end)
end)
