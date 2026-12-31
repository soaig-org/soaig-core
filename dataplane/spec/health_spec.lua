local dns = require "soaig.dns"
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
    assert.same({ timeout = 2000, ignore_body = true }, last_options)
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

  it("calls the health service of a gRPC target, through nginx", function()
    local check = snapshot.checked_upstreams[1].health_check
    check.protocol, check.host, check.unhealthy_after = "grpcs", "api.local", 1
    targets[1].host = "192.0.2.7"
    local bodies = { ["http://192.0.2.7:80/grpc.health.v1.Health/Check"] = "\0\0\0\0\2\8\2" }
    http.request:revert()
    stub(http, "request", function(url, options)
      urls[url] = options
      return bodies[url] ~= "refused" and { status = 200, body = bodies[url] or "\0\0\0\0\2\8\1" } or nil, "refused"
    end)
    health.check(snapshot)
    rounds(1)
    assert.is_true(targets[1].down)
    assert.is_false(targets[2].down)
    assert.matches("does not answer SERVING", request.logs[1].message)
    local options = urls["http://[::1]:81/grpc.health.v1.Health/Check"]
    assert.equal("grpcs://[::1]:81", options.headers["X-Soaig-Target"])
    assert.equal("api.local", options.host)
    assert.equal("/tmp/soaig/control.sock", options.socket)

    bodies["http://192.0.2.7:80/grpc.health.v1.Health/Check"] = "refused"
    targets[2].host = "unknown.invalid"
    stub(dns, "resolve", function(host) return host ~= "unknown.invalid" and host or nil, "no address found" end)
    rounds(2)
    dns.resolve:revert()
    assert.is_true(targets[2].down)
  end)

  it("calls a target that another authority signed through nginx", function()
    local upstream = snapshot.checked_upstreams[1]
    local check = upstream.health_check
    upstream.trust, check.protocol, check.host, check.unhealthy_after = {}, "https", "2001:db8::7", 1
    targets[1].host, targets[2].port = "192.0.2.7", 443
    local sent = {}
    http.request:revert()
    stub(http, "request", function(url, options)
      assert.equal("http://localhost/check", url)
      assert.equal("/tmp/soaig/control.sock", options.socket)
      assert.is_true(options.ignore_body)
      sent[#sent + 1] = options.headers
      return { status = 200 }
    end)
    health.check(snapshot)
    rounds(1)
    assert.is_false(targets[1].down)
    table.sort(sent, function(a, b) return a.Host > b.Host end)
    assert.same({
      { Host = "[2001:db8::7]:80", ["X-Soaig-Name"] = "2001:db8::7", ["X-Soaig-Target"] = "https://192.0.2.7:80/ok", ["X-Soaig-Upstream"] = upstream.id },
      { Host = "[2001:db8::7]", ["X-Soaig-Name"] = "2001:db8::7", ["X-Soaig-Target"] = "https://[::1]:443/ok", ["X-Soaig-Upstream"] = upstream.id },
    }, sent)

    targets[1].host = "unknown.invalid"
    stub(dns, "resolve", function() return nil, "no address found" end)
    rounds(2)
    dns.resolve:revert()
    assert.is_true(targets[1].down)
  end)

  it("tells nginx what must sign a target", function()
    local upstream = snapshot.checked_upstreams[1]
    upstream.trust = {}
    assert.equal(upstream.trust, health.trust_of(snapshot, upstream.id))
    assert.is_nil(health.trust_of(snapshot, "other"))
    assert.is_nil(health.trust_of(nil, "other"))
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
