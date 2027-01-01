local counters = require "soaig.counters"
local dns = require "soaig.dns"

describe("load", function()
  local load, addresses, real_addresses, a, b, service

  before_each(function()
    ngx.shared.soaig_counters:flush_all()
    addresses = { a = { "1.1.1.1" }, b = { "2.2.2.1" } }
    real_addresses = dns.addresses
    dns.addresses = function(host) return addresses[host] end
    load = helpers.fresh("soaig.load")
    a, b = { host = "a", port = 80, weight = 1 }, { host = "b", port = 80, weight = 1 }
    service = { distinct_targets = { a, b }, least_requests = true }
  end)

  after_each(function()
    dns.addresses = real_addresses
    helpers.reset()
  end)

  --- Sends a request whose turn is the one of this target. Returns its context.
  local function send(target, address)
    local ctx = { service = service, target = target, address = address }
    load.prefer_least(ctx)
    load.enter(ctx)
    return ctx
  end

  it("prefers the server with the fewest requests", function()
    local first = send(a, "1.1.1.1")
    assert.equal(a, first.target)
    local second = send(a, "1.1.1.1")
    assert.same({ b, "2.2.2.1" }, { second.target, second.address })
    load.leave(first)
    assert.equal(a, send(b, "2.2.2.1").target)
  end)

  it("keeps the turn among equals", function()
    send(a, "1.1.1.1")
    send(b, "2.2.2.1")
    assert.equal(b, send(b, "2.2.2.1").target)
  end)

  it("gives more requests to a larger weight", function()
    a.weight = 3
    local seen = { a = 0, b = 0 }
    for _ = 1, 40 do
      local host = send(b, "2.2.2.1").target.host
      seen[host] = seen[host] + 1
    end
    assert.same({ a = 30, b = 10 }, seen)
  end)

  it("shares the weight of a name between its addresses", function()
    addresses.b = { "2.2.2.1", "2.2.2.2" }
    local seen = {}
    for _ = 1, 40 do
      local address = send(a, "1.1.1.1").address
      seen[address] = (seen[address] or 0) + 1
    end
    assert.same({ ["1.1.1.1"] = 20, ["2.2.2.1"] = 10, ["2.2.2.2"] = 10 }, seen)
  end)

  it("leaves out the servers that cannot take a request", function()
    send(a, "1.1.1.1")
    b.weight = 0
    assert.equal(a, send(a, "1.1.1.1").target)
    b.weight, b.down = 1, true
    assert.equal(a, send(a, "1.1.1.1").target)
    b.down, addresses.b = nil, nil
    assert.equal(a, send(a, "1.1.1.1").target)
    -- Every check fails: the turn decides.
    a.down, addresses.b = true, { "2.2.2.1" }
    assert.equal(a, send(a, "1.1.1.1").target)
  end)

  it("counts nothing for the other upstreams", function()
    service.least_requests = nil
    for _ = 1, 2 do
      local ctx = send(a, "1.1.1.1")
      assert.equal(a, ctx.target)
      assert.is_nil(ctx.counted)
      load.leave(ctx)
    end
    assert.equal(0, counters.in_progress("load:1.1.1.1:80"))
  end)
end)
