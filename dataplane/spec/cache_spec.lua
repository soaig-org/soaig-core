describe("cache", function()
  local cache, redis, client, now, request, stored

  before_each(function()
    helpers.reset()
    redis = require "soaig.redis"
    cache = helpers.fresh("soaig.cache")
    now, stored = 1000, {}
    request = helpers.request({ now = function() return now end })
    client = {
      get = function(_, key) return stored[key] or ngx.null end,
      set = function(_, key, value, _, ttl)
        stored[key], client.ttl = value, ttl
        return "OK"
      end,
      set_keepalive = function() client.kept = true end,
      close = function() client.closed = true end,
    }
    stub(redis, "connect", function() return client, "refused" end)
    redis.init("redis://cache")
  end)
  after_each(function()
    redis.connect:revert()
    redis.init()
    helpers.reset()
  end)

  --- Runs what waits for the end of the phase.
  local function wait(premature)
    request.timer.callback(premature or false, unpack(request.timer.arguments))
  end

  local function forget_memory()
    ngx.shared.soaig_cache:flush_all()
  end

  it("keeps texts for the workers", function()
    assert.is_nil(cache.get("a"))
    assert.is_true(cache.set("a", "text", 60))
    assert.equal("text", cache.get("a"))
    assert.is_false(cache.set("b", ("x"):rep(2 * 1024 * 1024), 60))
    assert.is_nil(request.timer.callback)
    assert.stub(redis.connect).was_not_called()
  end)

  it("shares a text with the other gateways", function()
    cache.set("a", "text", 59.2, true)
    wait()
    assert.same({ ["soaig:cache:a"] = "text" }, stored)
    assert.equal(60, client.ttl)
    forget_memory()
    assert.is_nil(cache.get("a"))
    assert.equal("text", cache.get("a", true))
    assert.is_nil(cache.get("b", true))
    assert.is_true(client.kept)
    assert.is_nil(client.closed)
  end)

  it("sends nothing when the gateway stops", function()
    cache.set("a", "text", 60, true)
    wait(true)
    assert.same({}, stored)
  end)

  it("works alone without a server", function()
    redis.init()
    cache.set("a", "text", 60, true)
    assert.is_nil(request.timer.callback)
    assert.equal("text", cache.get("a", true))
    assert.is_nil(cache.get("b", true))
  end)

  it("does without a server that is down, for a while", function()
    local working = client
    client = nil
    assert.is_nil(cache.get("a", true))
    assert.is_nil(cache.get("a", true))
    assert.stub(redis.connect).was_called(1)
    assert.equal(1, #request.logs)
    client, now = working, now + 10
    stored["soaig:cache:a"] = "text"
    assert.equal("text", cache.get("a", true))
  end)

  it("closes a connection that failed", function()
    client.get = function() return nil, "timeout" end
    assert.is_nil(cache.get("a", true))
    assert.is_true(client.closed)
    assert.matches("timeout", request.logs[1].message)
  end)
end)
