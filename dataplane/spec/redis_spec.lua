local redis = require "soaig.redis"

describe("redis", function()
  after_each(function() redis.init() end)

  it("is not needed", function()
    redis.init("")
    assert.is_false(redis.is_set())
    redis.init("redis://cache")
    assert.is_true(redis.is_set())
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
end)
