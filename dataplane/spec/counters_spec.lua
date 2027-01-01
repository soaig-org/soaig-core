local real_dns = require "soaig.dns"

describe("counters", function()
  local counters, redis, server, calls, failure, refused, during, request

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
          if key == refused then
            queued[#queued + 1] = { false, "WRONGTYPE" }
            return
          end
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
    local loaded = package.loaded["soaig.redis"]
    redis = helpers.fresh("soaig.redis")
    counters = helpers.fresh("soaig.counters")
    package.loaded["resty.redis"], package.loaded["soaig.redis"] = nil, loaded
  end)

  before_each(function()
    helpers.reset()
    server, calls, failure, refused, during = {}, { ttl = {} }, nil, nil, nil
    request = helpers.request()
    stub(real_dns, "resolve", function(host)
      if host == "unknown" then
        return nil, "no address found"
      end
      return "10.0.0.5"
    end)
    redis.init("redis://cache")
  end)
  after_each(function()
    real_dns.resolve:revert()
    helpers.reset()
  end)

  it("counts alone by default", function()
    assert.equal(1, counters.add("a", 1, 60))
    assert.equal(1, counters.get("a"))
    assert.equal(0, counters.get("b"))
    assert.equal(0, counters.sync())
    redis.init(nil)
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
    redis.init("redis://unknown")
    assert.same({ nil, "no address found" }, { counters.sync() })
  end)

  it("counts the requests in progress", function()
    local first = counters.enter("p", 1)
    assert.is_string(first)
    assert.is_false(counters.enter("p", 1))
    assert.equal(1, counters.in_progress("p"))
    counters.leave(first)
    assert.equal(0, counters.in_progress("p"))
    -- The counter was forgotten before the end of the request.
    counters.leave(first)
    assert.equal(0, counters.in_progress("p"))
    counters.add(first, 1, 60)
    assert.is_string(counters.enter("p", 1))
    local incr = stub(ngx.shared.soaig_counters, "incr", function() return nil, "no memory" end)
    local counter, err = counters.enter("p", 1)
    incr:revert()
    assert.is_nil(counter)
    assert.equal("no memory", err)
  end)

  it("only tries again the changes that the server refused", function()
    refused = "soaig:b"
    counters.add("a", 1, 60, true)
    counters.add("b", 1, 60, true)
    for _ = 1, 3 do
      assert.same({ nil, "WRONGTYPE" }, { counters.sync() })
    end
    assert.equal(1, server["soaig:a"])
    assert.equal(1, counters.get("a"))
    refused = nil
    assert.equal(1, counters.sync())
    assert.equal(1, server["soaig:b"])
  end)

  it("exchanges everything on a timer", function()
    request.worker = { id = function() return 0 end }
    counters.init_worker()
    for i = 1, 1500 do
      counters.add("n" .. i, 1, 60, true)
    end
    request.timer.callback()
    assert.equal(1, server["soaig:n1500"])
    failure = "connect"
    counters.add("a", 1, 60, true)
    request.timer.callback()
    assert.equal("quotas are not shared, Redis does not answer: refused", request.logs[1].message)
  end)
end)
