local dns = require "soaig.dns"

describe("balancer", function()
  local balancer, calls, peer_error, keepalive_error, real_resolve, real_cached, real_known, real_addresses, addresses, unknown

  local function target(host)
    return { host = host, port = 80, weight = 1 }
  end

  local function service(targets, tls)
    return { host = "api.local", pool = tls and "api.local" or nil, targets = targets, distinct_targets = targets }
  end

  local function context(to, retries)
    local route = { service = to, retries = retries or 2, connect_timeout = 1, write_timeout = 2, read_timeout = 3 }
    return { service = to, route = route }
  end

  before_each(function()
    calls, peer_error, keepalive_error = {}, nil, nil
    addresses = { a = "1.1.1.1", b = "2.2.2.2" }
    package.loaded["ngx.balancer"] = {
      set_more_tries = function(count) calls.tries = count return true end,
      set_timeouts = function(...) calls.timeouts = { ... } return true end,
      set_current_peer = function(...) calls.peer = { ... } return not peer_error, peer_error end,
      enable_keepalive = function(...) calls.keepalive = { ... } return not keepalive_error, keepalive_error end,
    }
    real_resolve, real_cached, real_known, real_addresses = dns.resolve, dns.cached, dns.known, dns.addresses
    unknown = {}
    dns.resolve = function(host) return addresses[host], not addresses[host] and "unknown" or nil end
    dns.cached = dns.resolve
    dns.addresses = function(host) return { addresses[host] } end
    dns.known = function(host) return not unknown[host] and addresses[host] or nil end
    balancer = helpers.fresh("soaig.balancer")
  end)

  after_each(function()
    dns.resolve, dns.cached, dns.known, dns.addresses = real_resolve, real_cached, real_known, real_addresses
    package.loaded["ngx.balancer"] = nil
    package.loaded["soaig.balancer"] = nil
    helpers.reset()
  end)

  it("connects to the chosen target", function()
    local request = helpers.request()
    local ctx = context(service({ target("a") }))
    request.ctx.soaig = ctx
    assert.is_true(balancer.prepare(ctx))
    balancer.run()
    assert.same({ "1.1.1.1", 80 }, calls.peer)
    assert.equal(2, calls.tries)
    assert.same({ 1, 2, 3 }, calls.timeouts)
    assert.same({ 60, 10000 }, calls.keepalive)
  end)

  it("follows the limits of a service that replaces the one of the route", function()
    local request = helpers.request()
    local replacement = service({ target("b") })
    replacement.retries, replacement.connect_timeout, replacement.write_timeout, replacement.read_timeout = 0, 4, 5, 6
    local ctx = context(replacement)
    ctx.route.service = service({ target("a") })
    request.ctx.soaig = ctx
    assert.is_true(balancer.prepare(ctx))
    balancer.run()
    assert.is_nil(calls.tries)
    assert.same({ 4, 5, 6 }, calls.timeouts)
  end)

  it("leaves out unhealthy targets, unless they all are", function()
    local a, b = target("a"), target("b")
    local ctx = context(service({ a, b, a }))
    b.down = true
    for _ = 1, 4 do
      balancer.prepare(ctx)
      assert.equal(a, ctx.target)
    end
    a.down = true
    local seen = {}
    for _ = 1, 3 do
      balancer.prepare(ctx)
      seen[ctx.target.host] = true
    end
    assert.same({ a = true, b = true }, seen)
  end)

  it("separates the connections of TLS services", function()
    local request = helpers.request()
    local ctx = context(service({ target("a") }, true), 0)
    request.ctx.soaig = ctx
    balancer.prepare(ctx)
    balancer.run()
    assert.same({ "1.1.1.1", 80, "api.local" }, calls.peer)
    assert.is_nil(calls.tries)
  end)

  it("rotates between targets", function()
    local s = service({ target("a"), target("b") })
    local seen = {}
    for i = 1, 4 do
      local ctx = context(s)
      balancer.prepare(ctx)
      seen[i] = ctx.address
    end
    assert.equal(seen[1], seen[3])
    assert.equal(seen[2], seen[4])
    assert.not_equal(seen[1], seen[2])
  end)

  it("retries on another target", function()
    local request = helpers.request()
    local ctx = context(service({ target("a"), target("b") }))
    request.ctx.soaig = ctx
    balancer.prepare(ctx)
    balancer.run()
    local first = calls.peer[1]
    balancer.run()
    assert.not_equal(first, calls.peer[1])
    assert.equal(2, ctx.attempts)
  end)

  it("counts a request on the target that has it", function()
    local counters = require "soaig.counters"
    ngx.shared.soaig_counters:flush_all()
    local function counts()
      return counters.in_progress("load:1.1.1.1:80") + 10 * counters.in_progress("load:2.2.2.2:80")
    end
    local request = helpers.request()
    local to = service({ target("a"), target("b") })
    to.least_requests = true
    local ctx = context(to)
    request.ctx.soaig = ctx
    balancer.prepare(ctx)
    balancer.run()
    local first = counts()
    balancer.run()
    assert.same({ [1] = 10, [10] = 1 }, { [first] = counts(), [counts()] = first })
    -- The request goes to another service.
    balancer.prepare(ctx)
    assert.is_true(counts() == 1 or counts() == 10)
  end)

  it("sends a session to its target", function()
    local a, b = target("a"), target("b")
    local to = service({ a, b })
    local sessions = require "soaig.sessions"
    to.session = sessions.compile("u1", { a, b })
    helpers.request({ var = { http_cookie = sessions.cookie({ service = to, target = b, address = "2.2.2.2" }) } })
    for _ = 1, 4 do
      local ctx = context(to)
      assert.is_true(balancer.prepare(ctx))
      assert.same({ b, "2.2.2.2" }, { ctx.target, ctx.address })
    end
  end)

  it("retries on the same target when it is the only one", function()
    local request = helpers.request()
    local ctx = context(service({ target("a") }))
    request.ctx.soaig = ctx
    balancer.prepare(ctx)
    balancer.run()
    balancer.run()
    assert.equal("1.1.1.1", calls.peer[1])
  end)

  it("leaves out the targets whose name is not known", function()
    local s = service({ target("z"), target("b") })
    for _ = 1, 4 do
      local ctx = context(s, 0)
      assert.is_true(balancer.prepare(ctx))
      assert.equal("2.2.2.2", ctx.address)
      assert.equal("b", ctx.target.host)
    end
  end)

  it("waits for DNS when no address is in memory", function()
    unknown = { a = true, b = true }
    local ctx = context(service({ target("a"), target("b") }))
    assert.is_true(balancer.prepare(ctx))
    assert.equal(addresses[ctx.target.host], ctx.address)
    -- The other name was looked up meanwhile.
    local s = service({ target("z"), target("b") })
    for _ = 1, 2 do
      unknown = { b = true }
      dns.resolve = function(host)
        unknown = {}
        return addresses[host], "unknown"
      end
      ctx = context(s)
      assert.is_true(balancer.prepare(ctx))
      assert.equal("2.2.2.2", ctx.address)
    end
  end)

  it("explains why no target can be used", function()
    assert.same({ nil, "no target available" }, { balancer.prepare(context(service({}))) })
    assert.same({ nil, "cannot resolve z: unknown" }, { balancer.prepare(context(service({ target("z") }))) })
  end)

  it("reports errors of nginx", function()
    local request = helpers.request()
    local ctx = context(service({ target("a") }))
    request.ctx.soaig = ctx
    balancer.prepare(ctx)
    keepalive_error = "no pool"
    balancer.run()
    assert.matches("no pool", request.logs[1].message)
    peer_error = "bad address"
    balancer.run()
    assert.equal(502, request.exited)
  end)
end)
