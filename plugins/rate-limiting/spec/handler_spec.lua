local findings = require "soaig.findings"
local plugin = require "plugins.rate-limiting.handler"
local soaig = require "soaig"

describe("rate-limiting", function()
  local time

  before_each(function()
    helpers.reset()
    time = 1000000
  end)
  after_each(helpers.reset)

  local function prepare(limits, options)
    options = options or {}
    options.limits = limits
    options.by = options.by or "consumer"
    local conf = plugin.prepare(options)
    conf._id = options.id or "b1"
    return conf
  end

  local function call(conf, options)
    options = options or {}
    options.now = function() return time end
    local request = helpers.context(options)
    plugin.access(conf)
    if not request.exited then
      plugin.header_filter()
    end
    return request
  end

  it("stops above the limit", function()
    local conf = prepare({ { window = "minute", limit = 2 } })
    time = 60 * 100
    local request = call(conf)
    assert.same({ ["RateLimit-Limit"] = 2, ["RateLimit-Remaining"] = 1, ["RateLimit-Reset"] = 60 }, request.header)
    assert.equal(0, call(conf).header["RateLimit-Remaining"])
    request = call(conf)
    assert.equal(429, request.exited)
    assert.equal(60, request.header["Retry-After"])
    assert.equal(0, request.header["RateLimit-Remaining"])
  end)

  it("slides", function()
    local conf = prepare({ { window = "minute", limit = 10 } })
    time = 60 * 100
    for _ = 1, 10 do
      call(conf)
    end
    time = 60 * 101
    assert.equal(429, call(conf).exited)
    -- Halfway, half of the previous window still counts.
    time = 60 * 101 + 30
    for _ = 1, 5 do
      assert.is_nil(call(conf).exited)
    end
    assert.equal(429, call(conf).exited)
  end)

  it("does not use up a quota with refused requests", function()
    local conf = prepare({ { window = "day", limit = 3 }, { window = "second", limit = 1 } })
    time = 86400 * 100
    call(conf)
    for _ = 1, 5 do
      assert.equal(429, call(conf).exited)
    end
    time = time + 5
    assert.is_nil(call(conf).exited)
    time = time + 5
    assert.is_nil(call(conf).exited)
    time = time + 5
    assert.equal(3, call(conf).header["RateLimit-Limit"])
  end)

  it("counts by consumer, address, header or route", function()
    local app = { consumer = { id = "c1" } }
    local other = { consumer = { id = "c2" } }
    local one = { { window = "day", limit = 1 } }
    local function second_status(conf, first, second)
      call(conf, first)
      return call(conf, second).exited
    end
    assert.equal(429, second_status(prepare(one, { id = "1" }), app, app))
    assert.is_nil(second_status(prepare(one, { id = "2" }), app, other))
    assert.equal(429, second_status(prepare(one, { id = "3", by = "ip" }), app, other))
    assert.is_nil(second_status(prepare(one, { id = "4", by = "ip" }), {}, { var = { remote_addr = "192.0.2.9" } }))
    assert.equal(429, second_status(prepare(one, { id = "5", by = "route" }), {}, { var = { remote_addr = "192.0.2.9" } }))
    local by_header = { id = "6", by = "header", header_name = "X-Tenant" }
    assert.is_nil(second_status(prepare(one, by_header), { headers = { ["X-Tenant"] = "a" } }, { headers = { ["X-Tenant"] = "b" } }))
    assert.is_nil(call(prepare(one, by_header)).exited)
    assert.equal(429, call(prepare(one, by_header)).exited)
  end)

  it("tells the other plugins when an address is over its limit, and only an address", function()
    local app = { id = "c1", name = "app" }
    for by, expected in pairs({ ip = 1, consumer = 0, route = 0 }) do
      local conf = prepare({ { window = "day", limit = 1 } }, { id = by, by = by })
      call(conf, { consumer = app })
      assert.same({}, soaig.findings.list())
      assert.equal(429, call(conf, { consumer = app }).exited)
      assert.equal(expected, #soaig.findings.list())
    end
    assert.same({}, findings.report({ routes = { { id = "r1" } } }).counts)
  end)

  it("can hide its headers", function()
    local conf = prepare({ { window = "day", limit = 1 } }, { hide_headers = true })
    assert.same({}, call(conf).header)
    local refused = call(conf)
    assert.is_nil(refused.header["RateLimit-Limit"])
    assert.is_number(refused.header["Retry-After"])
  end)

  it("lets traffic pass when memory is full", function()
    local conf = prepare({ { window = "day", limit = 1 } })
    local request = helpers.context()
    request.shared = { soaig_counters = { get = function() end, incr = function() return nil, "no memory" end } }
    plugin.access(conf)
    assert.is_nil(request.exited)
    assert.matches("no memory", request.logs[1].message)
  end)

  it("counts the whole network of an IPv6 client", function()
    local conf = prepare({ { window = "minute", limit = 1 } })
    local function status(ip)
      return call(conf, { var = { remote_addr = ip } }).exited
    end
    assert.is_nil(status("2001:db8:1:2::1"))
    assert.equal(429, status("2001:db8:1:2:ffff::9"))
    assert.is_nil(status("2001:db8:1:3::1"))
    assert.is_nil(status("unix:"))
  end)
end)
