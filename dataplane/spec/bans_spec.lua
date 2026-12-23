local cjson = require "cjson.safe"
local real_dns = require "soaig.dns"

describe("bans", function()
  local bans, redis, now, request, snapshot, stream, failure, asked

  setup(function()
    package.loaded["resty.redis"] = { new = function()
      local queued
      return {
        set_timeouts = function() end,
        connect = function() return failure ~= "connect", "refused" end,
        init_pipeline = function() queued = {} end,
        xadd = function(_, key, ...)
          asked = { key, ... }
          stream[#stream + 1] = { tostring(#stream + 1), { "ban", (select(6, ...)) } }
          queued[#queued + 1] = failure == "command" and { false, "NOPERM" } or stream[#stream][1]
        end,
        xread = function(_, _, count, _, key, last)
          local entries = {}
          for i = tonumber(last) + 1, math.min(#stream, tonumber(last) + count) do
            entries[#entries + 1] = stream[i]
          end
          queued[#queued + 1] = entries[1] and { { key, entries } } or ngx.null
        end,
        commit_pipeline = function()
          if failure == "pipeline" then
            return nil, "timeout"
          end
          return queued
        end,
        set_keepalive = function() end,
        close = function() end,
      }
    end }
    package.loaded["soaig.redis"], redis = nil, package.loaded["soaig.redis"]
  end)

  before_each(function()
    helpers.reset()
    now, stream, failure = 1000000, {}, nil
    request = helpers.request()
    request.time = function() return now end
    request.worker = { id = function() return 0 end }
    stub(real_dns, "resolve", function() return "10.0.0.5" end)
    snapshot = { lifted_bans = {} }
    local shared = package.loaded["soaig.redis"]
    redis = helpers.fresh("soaig.redis")
    bans = helpers.fresh("soaig.bans")
    package.loaded["soaig.redis"] = shared
  end)
  after_each(function()
    real_dns.resolve:revert()
    helpers.reset()
  end)
  teardown(function() package.loaded["resty.redis"] = nil end)

  local function find(address)
    return bans.find(snapshot, "shop", address or "198.51.100.7")
  end

  local function add(client, options)
    options = options or {}
    return bans.add(client or find(), {
      duration = options.duration or 60, memory = 100, route = "orders", attacks = 10, abuse_score = 90,
    })
  end

  it("refuses a client until the end of its ban", function()
    assert.same({ workspace = "shop", address = "198.51.100.7", bans = 0, since = 0 }, find())
    assert.equal(1000060, add().expires_at)
    assert.equal(1000060, find().ban.expires_at)
    assert.same({ 1, 1000000 }, { find().bans, find().since })
    assert.is_nil(find("198.51.100.8").ban)
    assert.is_nil(bans.find(snapshot, "bank", "198.51.100.7").ban)
    now = now + 60
    assert.is_nil(find().ban)
    -- It is remembered, for the next one.
    assert.equal(1, find().bans)
    assert.equal(2, add().bans)
  end)

  it("bans once for the requests that decide together", function()
    local first, second = find(), find()
    assert.is_table(add(first))
    now = now + 1
    assert.is_nil(add(second))
    assert.equal(1, find().bans)
  end)

  it("forgets what an editor lifts", function()
    add()
    snapshot.lifted_bans["shop|198.51.100.7"] = now
    assert.same({ workspace = "shop", address = "198.51.100.7", bans = 0, since = now }, find())
    assert.same({}, bans.report(snapshot))
    now = now + 1
    assert.equal(1, add().bans)
    assert.is_table(find().ban)
  end)

  it("lets one request decide", function()
    local client = find()
    assert.is_true(bans.claim(client, 60))
    assert.is_false(bans.claim(client, 60))
    assert.is_true(bans.claim(find("198.51.100.8"), 60))
    bans.hold(client, 0.001)
    ngx.sleep = nil
    ngx.sleep(0.01)
    assert.is_true(bans.claim(client, 60))
  end)

  it("reports the current bans, the latest first", function()
    bans.claim(find(), 60)
    local client = find()
    client.country = "FR"
    add(client, { duration = 10 })
    now = now + 5
    add(find("2001:db8::/64"))
    local report = bans.report(snapshot)
    assert.equal("2001:db8::/64", report[1].address)
    assert.same({
      workspace = "shop", address = "198.51.100.7", country = "FR", route = "orders", attacks = 10, abuse_score = 90, bans = 1,
      banned_at = 1000000, expires_at = 1000010,
    }, report[2])
    now = now + 5
    assert.equal(1, #bans.report(snapshot))
    for i = 1, 1100 do
      add(find("n" .. i))
    end
    assert.equal(1000, #bans.report(snapshot))
    assert.equal("[]", cjson.encode(bans.report()))
  end)

  describe("with Redis", function()
    before_each(function() redis.init("redis://cache") end)

    local function from_elsewhere(fields)
      local ban = {
        workspace = "shop", address = "198.51.100.9", bans = 1, banned_at = now, expires_at = now + 60,
        forgotten_at = now + 160,
      }
      for name, value in pairs(fields or {}) do
        ban[name] = value
      end
      stream[#stream + 1] = { tostring(#stream + 1), { "ban", cjson.encode(ban) } }
    end

    it("shares the bans", function()
      add()
      from_elsewhere()
      assert.equal(2, bans.sync())
      assert.same({ "soaig:bans", "MAXLEN", "~", 10000, "*", "ban" }, { unpack(asked, 1, 6) })
      assert.equal("198.51.100.7", cjson.decode(asked[7]).address)
      assert.is_table(find("198.51.100.9").ban)
      assert.equal(0, bans.sync())
      assert.equal(2, #stream)
    end)

    it("keeps the latest ban of a client", function()
      from_elsewhere({ banned_at = now - 10, bans = 1 })
      from_elsewhere({ banned_at = now, bans = 2 })
      from_elsewhere({ banned_at = now - 5, bans = 3 })
      bans.sync()
      assert.equal(2, find("198.51.100.9").bans)
    end)

    it("ignores what is over or not understood", function()
      from_elsewhere({ forgotten_at = now })
      stream[2] = { "2", { "ban", "{" } }
      stream[3] = { "3", { "ban", "{}" } }
      from_elsewhere({ address = "198.51.100.10" })
      assert.equal(4, bans.sync())
      assert.equal(0, find("198.51.100.9").bans)
      assert.is_table(find("198.51.100.10").ban)
    end)

    it("keeps the bans for later when the server is down", function()
      add()
      for reason, message in pairs({ connect = "refused", pipeline = "timeout", command = "NOPERM" }) do
        failure = reason
        assert.same({ nil, message }, { bans.sync() })
        assert.is_table(find().ban)
      end
      failure, stream = nil, {}
      assert.equal(1, bans.sync())
      assert.equal(1, #stream)
    end)

    it("reads everything on a timer, once a plugin bans", function()
      bans.init_worker()
      for i = 1, 1500 do
        from_elsewhere({ address = "n" .. i })
      end
      request.timer.callback()
      assert.is_nil(find("n1").ban)
      bans.use()
      request.timer.callback()
      assert.is_table(find("n1500").ban)
      failure = "connect"
      request.timer.callback()
      assert.equal("bans are not shared, Redis does not answer: refused", request.logs[1].message)
    end)
  end)
end)
