local cjson = require "cjson.safe"
local soaig = require "soaig"

describe("under-attack", function()
  local plugin, now
  local KEY = "k3y"

  before_each(function()
    helpers.reset()
    plugin = helpers.fresh("plugins.under-attack.handler")
    now = 1893456000
    stub(soaig.metrics, "inc")
    stub(soaig.findings, "record")
  end)
  after_each(function()
    soaig.metrics.inc:revert()
    soaig.findings.record:revert()
    helpers.reset()
  end)

  local function settings(options)
    local conf = {
      refuse = false, requests = 2, connections = 100, total = 100, header_names = { "X-API-Key" },
      never = { "198.51.100.0/28" }, private_addresses = false,
    }
    for name, value in pairs(options or {}) do
      conf[name] = value
    end
    conf = assert(plugin.prepare(conf))
    conf._id = "p1"
    return conf
  end

  --- Starts a request, which goes on until finish().
  local function start(conf, ip, options)
    options = options or {}
    options.var = { remote_addr = ip or "203.0.113.7" }
    options.now = function() return now end
    options.consumers = { { id = "c1", workspace = "default" }, { id = "c2", workspace = "other" } }
    options.credentials = { ["key-auth"] = {
      [soaig.crypto.sha256(KEY)] = { consumer = "c1" },
      [soaig.crypto.sha256("elsewhere")] = { consumer = "c2" },
    } }
    local request = helpers.context(options)
    if options.accepted then
      soaig.credentials.accept(options.accepted)
    end
    plugin.access(conf)
    return request
  end

  local function finish(request)
    _G.ngx = request
    plugin.log()
  end

  local function code_of(request)
    return cjson.decode(request.body()).error.code
  end

  it("limits the requests of an address, then forgets them", function()
    local conf = settings()
    assert.is_nil(start(conf).exited)
    assert.is_nil(start(conf).exited)
    local refused = start(conf)
    assert.equal(429, refused.exited)
    assert.equal(10, refused.header["Retry-After"])
    assert.equal("under_attack", code_of(refused))
    assert.same({ { finding = "over_limit", refused = true } }, soaig.findings.list())
    assert.stub(soaig.findings.record).was_called_with(conf, { finding = "under_attack", refused = true })
    assert.stub(soaig.metrics.inc).was_called_with("soaig_under_attack_refused_total", 'workspace="default"')
    assert.is_nil(start(conf, "203.0.113.8").exited)
    now = now + 10
    assert.is_nil(start(conf).exited)
  end)

  it("limits the requests that an address has in progress", function()
    local conf = settings({ requests = 100, connections = 1 })
    local first = start(conf)
    local refused = start(conf)
    assert.equal(429, refused.exited)
    finish(refused)
    assert.equal(429, start(conf).exited)
    finish(first)
    assert.is_nil(start(conf).exited)
  end)

  it("limits all the addresses together", function()
    local conf = settings({ total = 2 })
    start(conf, "203.0.113.1")
    start(conf, "203.0.113.2")
    local refused = start(conf, "203.0.113.3")
    assert.equal(503, refused.exited)
    assert.equal("under_attack", code_of(refused))
    -- The address did nothing wrong.
    assert.same({}, soaig.findings.list())
    now = now + 1
    assert.is_nil(start(conf, "203.0.113.4").exited)
  end)

  it("lets the known clients pass", function()
    local conf = settings({ refuse = true })
    assert.equal(503, start(conf).exited)
    assert.is_nil(start(conf, nil, { consumer = { id = "c1" } }).exited)
    assert.is_nil(start(conf, nil, { accepted = { name = "jwt" } }).exited)
    assert.is_nil(start(conf, nil, { headers = { ["X-API-Key"] = KEY } }).exited)
    assert.is_nil(start(conf, nil, { headers = { ["X-API-Key"] = "Bearer " .. KEY } }).exited)
    assert.is_nil(start(conf, "198.51.100.3").exited)
    for _, key in ipairs({ "unknown", "elsewhere", KEY:rep(200) }) do
      assert.equal(503, start(conf, nil, { headers = { ["X-API-Key"] = key } }).exited)
    end
  end)

  it("only counts a private address in the total", function()
    local conf = settings({ requests = 1, total = 3 })
    for _, ip in ipairs({ "10.0.0.7", "10.0.0.7", "unix:" }) do
      assert.is_nil(start(conf, ip).exited)
    end
    assert.equal(503, start(conf, "10.0.0.7").exited)
    conf = settings({ requests = 1, private_addresses = true })
    now = now + 10
    start(conf, "10.0.0.7")
    assert.equal(429, start(conf, "10.0.0.7").exited)
  end)

  it("stops by itself", function()
    for _, date in ipairs({
      "2030-01-01T00:00:10Z", "2030-01-01t00:00:10.5z", "2030-01-01T02:00:10+02:00", "2029-12-31T18:30:10-05:30",
    }) do
      now = 1893456009
      local conf = settings({ refuse = true, ends_at = date })
      assert.equal(503, start(conf).exited, date)
      now = 1893456010
      assert.is_nil(start(conf).exited, date)
    end
  end)

  it("knows the length of the months", function()
    for date, seconds in pairs({
      ["1970-01-01T00:00:00Z"] = 0, ["2028-02-29T12:00:00Z"] = 1835438400, ["2028-03-01T00:00:00Z"] = 1835481600,
      ["2027-12-31T23:59:59Z"] = 1830297599,
    }) do
      assert.equal(seconds, settings({ ends_at = date }).ends_at, date)
    end
  end)

  it("lets the requests pass when memory is full", function()
    local add = stub(soaig.counters, "add", function() return nil, "no memory" end)
    local enter = stub(soaig.counters, "enter", function() return nil, "no memory" end)
    local request = start(settings({ requests = 1 }))
    add:revert()
    enter:revert()
    assert.is_nil(request.exited)
    assert.equal("under-attack: request not counted: no memory", request.logs[1].message)
    finish(request)
  end)

  it("refuses settings that it cannot read", function()
    assert.same({ nil, "invalid address x" }, { plugin.prepare({ never = { "x" } }) })
    assert.same({ nil, "invalid date soon" }, { plugin.prepare({ never = {}, ends_at = "soon" }) })
  end)
end)
