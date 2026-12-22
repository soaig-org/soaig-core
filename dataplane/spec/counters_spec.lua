local real_dns = require "soaig.dns"

describe("counters", function()
  local counters, server, calls, failure, during, request

  setup(function()
    package.loaded["resty.redis"] = { new = function()
      local queued
      return {
        set_timeouts = function() end,
        connect = function(_, host, port, options)
          calls.connect = { host = host, port = port, options = options }
          return failure ~= "connect", "refused"
        end,
        init_pipeline = function() queued = {} end,
        incrby = function(_, key, amount)
          server[key] = (server[key] or 0) + amount
          queued[#queued + 1] = failure == "command" and { false, "READONLY" } or server[key]
        end,
        expire = function(_, key, ttl) calls.ttl[key] = ttl queued[#queued + 1] = 1 end,
        commit_pipeline = function()
          if during then
            during()
          end
          if failure == "pipeline" then
            return nil, "timeout"
          end
          return queued
        end,
        set_keepalive = function() end,
        close = function() calls.closed = true end,
      }
    end }
    counters = helpers.fresh("soaig.counters")
    package.loaded["resty.redis"] = nil
  end)

  before_each(function()
    helpers.reset()
    server, calls, failure, during = {}, { ttl = {} }, nil, nil
    request = helpers.request()
    stub(real_dns, "resolve", function(host)
      if host == "unknown" then
        return nil, "no address found"
      end
      return "10.0.0.5"
    end)
    counters.init("redis://cache")
  end)
  after_each(function()
    real_dns.resolve:revert()
    helpers.reset()
  end)

  it("reads the address of the server", function()
    assert.same({ tls = false, host = "cache", port = 6379 }, counters.parse("redis://cache"))
    assert.same({ tls = true, host = "cache.test", port = 6380, database = 2, user = "me", password = "p@ss:w" },
      counters.parse("rediss://me:p%40ss:w@cache.test:6380/2"))
    assert.equal("secret", counters.parse("redis://:secret@cache").password)
    assert.has_error(function() counters.init("http://cache") end,
      "SOAIG_REDIS_URL: the address must start with redis:// or rediss://")
    assert.has_error(function() counters.init("redis://a/b/c") end)
  end)

  it("counts alone by default", function()
    assert.equal(1, counters.add("a", 1, 60))
    assert.equal(1, counters.get("a"))
    assert.equal(0, counters.get("b"))
    assert.equal(0, counters.sync())
    counters.init(nil)
    counters.add("a", 1, 60, true)
    assert.equal(0, counters.sync())
    assert.same({}, server)
  end)

  it("refuses an amount that would spoil the counter", function()
    counters.add("a", 1, 60)
    for _, amount in ipairs({ 0 / 0, math.huge, -math.huge }) do
      assert.same({ nil, "the amount is not a finite number" }, { counters.add("a", amount, 60) })
    end
    assert.equal(1, counters.get("a"))
  end)

  it("adds up the counts of several gateways", function()
    server["soaig:a"] = 10
    counters.add("a", 1, 60, true)
    counters.add("a", 1, 60, true)
    counters.add("b", 1, 120, true)
    assert.equal(2, counters.sync())
    assert.equal(12, server["soaig:a"])
    assert.same({ ["soaig:a"] = 60, ["soaig:b"] = 120 }, calls.ttl)
    assert.equal(12, counters.get("a"))
    assert.equal(1, counters.get("b"))
    assert.equal(0, counters.sync())
  end)

  it("keeps what is counted during an exchange", function()
    counters.add("a", 1, 60, true)
    server["soaig:a"] = 5
    during = function() counters.add("a", 1, 60, true) end
    counters.sync()
    assert.equal(7, counters.get("a"))
    during = nil
    counters.sync()
    assert.equal(7, server["soaig:a"])
    assert.equal(7, counters.get("a"))
  end)

  it("learns the total from refused requests, without counting them", function()
    server["soaig:a"] = 5
    counters.add("a", 1, 60, true)
    counters.add("a", -1, 60, true)
    counters.sync()
    assert.equal(5, server["soaig:a"])
    assert.equal(5, counters.get("a"))
  end)

  it("shares what is taken back after an exchange", function()
    for _ = 1, 4 do
      counters.add("a", 1000, 60, true)
      counters.sync()
      counters.add("a", -600, 60, true)
      counters.sync()
    end
    assert.equal(1600, server["soaig:a"])
    assert.equal(1600, counters.get("a"))
  end)

  it("shares what is taken back while the server is down", function()
    counters.add("a", 1, 60, true)
    counters.add("a", 1, 60, true)
    failure = "pipeline"
    during = function() counters.add("a", -1, 60, true) end
    counters.sync()
    failure, during, server = nil, nil, {}
    counters.sync()
    assert.equal(1, server["soaig:a"])
    assert.equal(1, counters.get("a"))
  end)

  it("sends a counter once for each exchange", function()
    for _ = 1, 10 do
      counters.add("a", 1, 60, true)
      counters.add("a", -1, 60, true)
    end
    assert.equal(1, counters.sync())
  end)

  it("puts a counter on the list again when memory was full", function()
    local dict = ngx.shared.soaig_counters
    local rpush = stub(getmetatable(dict).__index, "rpush", function() return nil, "no memory" end)
    counters.add("a", 1, 60, true)
    rpush:revert()
    assert.equal(0, counters.sync())
    counters.add("a", 1, 60, true)
    counters.sync()
    assert.equal(2, server["soaig:a"])
  end)

  it("counts alone while the server is down, then catches up", function()
    for _, reason in ipairs({ "connect", "pipeline" }) do
      failure = reason
      counters.add("a", 1, 60, true)
      server = {}
      local count, err = counters.sync()
      assert.is_nil(count)
      assert.is_string(err)
    end
    assert.equal(2, counters.get("a"))
    failure, server = nil, {}
    counters.sync()
    assert.equal(2, server["soaig:a"])

    failure = "command"
    counters.add("a", 1, 60, true)
    assert.same({ nil, "READONLY" }, { counters.sync() })
    counters.init("redis://unknown")
    assert.same({ nil, "no address found" }, { counters.sync() })
  end)

  it("runs in one worker", function()
    local now = 1000
    request = helpers.request({ now = function() return now end })
    request.worker = { id = function() return 1 end }
    counters.init_worker()
    assert.is_nil(request.timer.callback)
    request.worker = { id = function() return 0 end }
    counters.init_worker()
    local tick = request.timer.callback
    counters.add("a", 1, 60, true)
    tick(true)
    assert.is_nil(server["soaig:a"])
    during = function() tick() end
    tick()
    assert.equal(1, server["soaig:a"])

    during = function() error("boom") end
    counters.add("a", 1, 60, true)
    tick()
    counters.add("a", 1, 60, true)
    tick()
    assert.equal(1, #request.logs)
    assert.matches("boom", request.logs[1].message)
    during, failure, now = nil, "connect", now + 10
    counters.add("b", 1, 60, true)
    tick()
    assert.matches("refused", request.logs[2].message)
  end)
end)
