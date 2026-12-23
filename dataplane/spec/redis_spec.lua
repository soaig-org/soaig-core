local redis = require "soaig.redis"

describe("redis", function()
  local now, request

  before_each(function()
    now = 1000
    request = helpers.request({ now = function() return now end })
    request.worker = { id = function() return 0 end }
    redis.init("redis://cache")
  end)
  after_each(function()
    redis.init()
    helpers.reset()
  end)

  it("reads the address of the server", function()
    assert.same({ tls = false, host = "cache", port = 6379 }, redis.parse("redis://cache"))
    assert.same({ tls = true, host = "cache.test", port = 6380, database = 2, user = "me", password = "p@ss:w" },
      redis.parse("rediss://me:p%40ss:w@cache.test:6380/2"))
    assert.equal("secret", redis.parse("redis://:secret@cache").password)
    assert.has_error(function() redis.init("http://cache") end,
      "SOAIG_REDIS_URL: the address must start with redis:// or rediss://")
    assert.has_error(function() redis.init("redis://a/b/c") end)
  end)

  it("exchanges in one worker, when there is a server", function()
    request.worker = { id = function() return 1 end }
    redis.every(1, "no", function() end)
    assert.is_nil(request.timer.callback)
    request.worker = { id = function() return 0 end }
    redis.init("")
    redis.every(1, "no", function() end)
    assert.is_nil(request.timer.callback)
  end)

  it("never exchanges twice at once", function()
    local calls = 0
    redis.every(1, "no", function()
      calls = calls + 1
      request.timer.callback()
    end)
    request.timer.callback(true)
    assert.equal(0, calls)
    request.timer.callback()
    request.timer.callback()
    assert.equal(2, calls)
  end)

  it("logs the failures now and then", function()
    local exchange = function() error("boom", 0) end
    redis.every(1, "nothing is shared", function() return exchange() end)
    request.timer.callback()
    request.timer.callback()
    assert.equal(1, #request.logs)
    assert.equal("nothing is shared, Redis does not answer: boom", request.logs[1].message)
    exchange, now = function() return nil, "refused" end, now + 10
    request.timer.callback()
    assert.matches("refused", request.logs[2].message)
  end)
end)
