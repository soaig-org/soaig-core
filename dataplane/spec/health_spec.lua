local health = require "soaig.health"
local http = require "soaig.http"

describe("health checks", function()
  local request, now, answers, urls, snapshot, targets, last_options

  before_each(function()
    now = 1000
    urls, answers = {}, {}
    request = helpers.request({ now = function() return now end })
    request.timer.at = function(_, callback, ...)
      callback(false, ...)
      return true
    end
    stub(http, "request", function(url, options)
      urls[#urls + 1] = url
      last_options = options
      local answer = answers[url]
      if type(answer) == "string" then
        return nil, answer
      elseif type(answer) == "function" then
        return answer()
      end
      return { status = answer or 200 }
    end)
    targets = { { host = "a", port = 80 }, { host = "::1", port = 81 } }
    snapshot = { checked_upstreams = { {
      id = "u" .. math.random(1e9), name = "orders", targets = targets,
      health_check = { protocol = "http", path = "/ok", interval = 5, timeout = 2, healthy_after = 2, unhealthy_after = 3 },
    } } }
  end)

  after_each(function()
    http.request:revert()
    helpers.reset()
  end)

  local function rounds(count)
    for _ = 1, count do
      now = now + 5
      health.check(snapshot)
      health.sync(snapshot)
    end
  end

  it("spreads the first checks, then respects the interval", function()
    health.check(snapshot)
    assert.equal(0, #urls)
    rounds(1)
    table.sort(urls)
    assert.same({ "http://[::1]:81/ok", "http://a:80/ok" }, urls)
    assert.same({ timeout = 2000, keepalive = false }, last_options)
    now = now + 1
    health.check(snapshot)
    assert.equal(2, #urls)
  end)

  it("takes a target out after some failures, and back after some successes", function()
    health.check(snapshot)
    answers["http://a:80/ok"] = 500
    rounds(2)
    assert.is_false(targets[1].down)
    answers["http://a:80/ok"] = "connection refused"
    rounds(1)
    assert.is_true(targets[1].down)
    assert.is_false(targets[2].down)
    assert.matches("target a:80 of upstream orders is unhealthy: connection refused", request.logs[1].message)
    assert.same({
      { upstream = "orders", target = "a:80", healthy = false }, { upstream = "orders", target = "::1:81", healthy = true },
    }, health.report(snapshot))

    answers["http://a:80/ok"] = 204
    rounds(1)
    assert.is_true(targets[1].down)
    rounds(1)
    assert.is_false(targets[1].down)
    assert.matches("healthy again", request.logs[2].message)
  end)

  it("counts a crash as a failure", function()
    health.check(snapshot)
    answers["http://a:80/ok"] = function() error("boom") end
    rounds(3)
    assert.is_true(targets[1].down)
  end)

  it("tries again later when no timer is available", function()
    health.check(snapshot)
    request.timer.at = function() return nil, "too many pending timers" end
    rounds(1)
    assert.matches("too many pending timers", request.logs[1].message)
    request.timer.at = function(_, callback, ...) callback(true, ...) return true end
    rounds(1)
    assert.equal(0, #urls)
  end)

  it("runs in one worker, and every worker follows", function()
    local worker = 1
    request.worker = { id = function() return worker end }
    health.init_worker(function() return snapshot end)
    local tick = request.timer.callback
    tick()
    now = now + 5
    tick()
    assert.equal(0, #urls)
    assert.is_false(targets[1].down)
    worker = 0
    tick()
    now = now + 5
    tick()
    assert.equal(2, #urls)
    tick(true)
    assert.same({}, health.report(nil))
  end)
end)
