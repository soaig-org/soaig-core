local cjson = require "cjson.safe"
local soaig = require "soaig"

describe("connection-limiting", function()
  local plugin, now

  before_each(function()
    helpers.reset()
    plugin = helpers.fresh("plugins.connection-limiting.handler")
    now = 3600 * 100
    stub(soaig.metrics, "inc")
  end)
  after_each(function()
    soaig.metrics.inc:revert()
    helpers.reset()
  end)

  local function settings(options)
    local conf = { connections = 2, never = { "198.51.100.0/28" }, private_addresses = false }
    for name, value in pairs(options or {}) do
      conf[name] = value
    end
    conf = assert(plugin.prepare(conf))
    conf._id = conf._id or "p1"
    return conf
  end

  --- Starts a request, which goes on until finish().
  local function start(conf, ip)
    local request = helpers.context({ var = { remote_addr = ip or "203.0.113.7" }, now = function() return now end })
    plugin.access(conf)
    return request
  end

  local function finish(request)
    _G.ngx = request
    plugin.log()
  end

  it("refuses an address that has too many requests in progress", function()
    local conf = settings()
    local first = start(conf)
    assert.is_nil(start(conf).exited)
    local refused = start(conf)
    assert.equal(429, refused.exited)
    assert.equal(1, refused.header["Retry-After"])
    assert.same({ { finding = "over_limit", refused = true } }, soaig.findings.list())
    assert.equal("too_many_connections", cjson.decode(refused.body()).error.code)
    assert.stub(soaig.metrics.inc).was_called_with("soaig_connections_refused_total", 'workspace="default"')
    assert.is_nil(start(conf, "203.0.113.8").exited)
    -- A refused request leaves the count as it was.
    finish(refused)
    assert.equal(429, start(conf).exited)
    finish(first)
    assert.is_nil(start(conf).exited)
    assert.equal(429, start(conf).exited)
  end)

  it("counts the network of an IPv6 address", function()
    local conf = settings({ connections = 1 })
    assert.is_nil(start(conf, "2001:db8:1:2::1").exited)
    assert.equal(429, start(conf, "2001:db8:1:2::2").exited)
    assert.is_nil(start(conf, "2001:db8:1:3::1").exited)
  end)

  it("limits neither a private address nor the ones of the list", function()
    local conf = settings({ connections = 1 })
    for _, ip in ipairs({ "10.0.0.7", "198.51.100.3", "unix:" }) do
      start(conf, ip)
      local request = start(conf, ip)
      assert.is_nil(request.exited)
      finish(request)
    end
    conf = settings({ connections = 1, private_addresses = true })
    start(conf, "10.0.0.7")
    assert.equal(429, start(conf, "10.0.0.7").exited)
  end)

  it("still counts a request of the hour before, then forgets it", function()
    local conf = settings({ connections = 1 })
    now = now + 3599
    local long = start(conf)
    now = now + 1
    assert.equal(429, start(conf).exited)
    finish(long)
    assert.is_nil(start(conf).exited)
    now = now + 7200
    assert.is_nil(start(conf).exited)
  end)

  it("lets the requests pass when memory is full", function()
    local enter = stub(soaig.counters, "enter", function() return nil, "no memory" end)
    local request = start(settings({ connections = 1 }))
    enter:revert()
    assert.is_nil(request.exited)
    assert.equal("connection-limiting: request not counted: no memory", request.logs[1].message)
  end)

  it("refuses an address that it cannot read in the settings", function()
    assert.same({ nil, "invalid address x" }, { plugin.prepare({ never = { "x" } }) })
  end)
end)
