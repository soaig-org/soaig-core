local resolver = require "resty.dns.resolver"

describe("dns", function()
  local dns, records, queries, real_new, files

  local function init(resolv, hosts)
    files = { helpers.write(resolv), helpers.write(hosts or "") }
    dns.init(files[1], files[2])
  end

  before_each(function()
    dns = helpers.fresh("soaig.dns")
    records, queries = {}, {}
    real_new = resolver.new
    resolver.new = function() -- luacheck: ignore
      if records.failure then
        return nil, records.failure
      end
      return {
        query = function(_, name, options)
          queries[#queries + 1] = name .. "/" .. options.qtype
          local answer = records[name .. "/" .. options.qtype]
          if type(answer) == "string" then
            return nil, answer
          end
          return answer or { errcode = 3 }
        end,
      }
    end
  end)

  after_each(function()
    resolver.new = real_new -- luacheck: ignore
    for _, name in ipairs(files or {}) do
      os.remove(name)
    end
    helpers.reset()
  end)

  it("parses system files", function()
    init("", "")
    local parsed = dns.parse(
      helpers.write("# comment\nnameserver 10.0.0.1\nnameserver fe80::1%eth0\nsearch a.local b.local\noptions timeout:1 ndots:5\n"),
      helpers.write("::1 localhost\n127.0.0.1 localhost me # comment\n# 1.1.1.1 no\n")
    )
    assert.same({ "10.0.0.1", "[fe80::1]" }, parsed.nameservers)
    assert.same({ "a.local", "b.local" }, parsed.search)
    assert.equal(5, parsed.ndots)
    assert.same({ localhost = "127.0.0.1", me = "127.0.0.1" }, parsed.hosts)
    assert.same({}, dns.parse("/none", "/none").nameservers)
  end)

  it("reads the files of the system by default", function()
    dns.init()
    assert.is_string(dns.cached("localhost"))
  end)

  it("answers addresses and known hosts from memory", function()
    init("nameserver 10.0.0.1", "10.1.1.1 orders")
    assert.equal("192.0.2.4", dns.resolve("192.0.2.4"))
    assert.equal("::1", dns.resolve("::1"))
    assert.equal("10.1.1.1", dns.resolve("orders"))
    assert.same({}, queries)
  end)

  it("rotates between addresses and caches them", function()
    init("nameserver 10.0.0.1")
    records["api.com/1"] = { { cname = "x" }, { address = "1.1.1.1", ttl = 30 }, { address = "2.2.2.2", ttl = 30 } }
    assert.equal("1.1.1.1", dns.resolve("api.com"))
    assert.equal("2.2.2.2", dns.resolve("api.com"))
    assert.equal("1.1.1.1", dns.resolve("api.com"))
    assert.same({ "api.com/1" }, queries)
  end)

  it("follows search domains", function()
    init("nameserver 10.0.0.1\nsearch ns.svc svc\noptions ndots:2")
    records["orders.svc/28"] = { { address = "[fd00::1]", ttl = 5 } }
    assert.equal("[fd00::1]", dns.resolve("orders"))
    assert.same({ "orders.ns.svc/1", "orders.ns.svc/28", "orders.svc/1", "orders.svc/28" }, queries)
    queries = {}
    records["a.b.c/1"] = { { address = "1.1.1.1", ttl = 5 } }
    dns.resolve("a.b.c.")
    dns.resolve("a.b.c")
    assert.same({ "a.b.c/1", "a.b.c/1" }, queries)
  end)

  it("remembers failures briefly", function()
    init("nameserver 10.0.0.1")
    records["bad.com/1"] = "timeout"
    records["bad.com/28"] = "timeout"
    assert.same({ nil, "timeout" }, { dns.resolve("bad.com") })
    assert.same({ nil, "timeout" }, { dns.resolve("bad.com") })
    assert.equal(2, #queries)
    assert.is_nil(dns.resolve("nothing.com"))
    records.failure = "no socket"
    assert.same({ nil, "no socket" }, { dns.resolve("other.com") })
    init("")
    assert.same({ nil, "no nameserver configured" }, { dns.resolve("x.com") })
  end)

  it("asks once for the requests that need the same host", function()
    init("nameserver 10.0.0.1")
    records["api.com/1"] = { { address = "1.1.1.1", ttl = 30 } }
    local answer = resolver.new
    resolver.new = function() -- luacheck: ignore
      ngx.sleep(0.01)
      return answer()
    end
    local other = ngx.thread.spawn(dns.resolve, "api.com")
    assert.equal("1.1.1.1", dns.resolve("api.com"))
    assert.same({ true, "1.1.1.1" }, { ngx.thread.wait(other) })
    assert.same({ "api.com/1" }, queries)
  end)

  it("looks up a host in the background", function()
    init("nameserver 10.0.0.1", "10.1.1.1 orders")
    local request = helpers.request()
    assert.equal("10.1.1.1", dns.known("orders"))
    assert.is_nil(request.timer.callback)
    records["api.com/1"] = { { address = "1.1.1.1", ttl = 30 } }
    for _, host in ipairs({ "api.com", "bad.com" }) do
      assert.is_nil(dns.known(host))
      request.timer.callback(false, host)
      request.timer.callback = nil
    end
    assert.equal("1.1.1.1", dns.known("api.com"))
    -- The failure is remembered.
    assert.is_nil(dns.known("bad.com"))
    assert.is_nil(request.timer.callback)
  end)

  it("serves an expired answer while it refreshes it", function()
    init("nameserver 10.0.0.1")
    local time = ngx.now()
    local request = helpers.request({ now = function() return time end })
    records["api.com/1"] = { { address = "1.1.1.1", ttl = 1 } }
    dns.resolve("api.com")
    time = time + 10

    records["api.com/1"] = "timeout"
    assert.equal("1.1.1.1", dns.cached("api.com"))
    request.timer.callback(false, "api.com")
    assert.matches("DNS refresh of api.com failed", request.logs[1].message)

    time = time + 10
    records["api.com/1"] = { { address = "3.3.3.3", ttl = 60 } }
    records["api.com/28"] = nil
    assert.equal("1.1.1.1", dns.cached("api.com"))
    request.timer.callback(false, "api.com")
    assert.equal("3.3.3.3", dns.cached("api.com"))
    request.timer.callback(true, "api.com")
  end)

  it("lists the addresses in memory", function()
    init("nameserver 10.0.0.1")
    local request = helpers.request()
    records["api.com/1"] = { { address = "1.1.1.1", ttl = 60 }, { address = "2.2.2.2", ttl = 60 } }
    assert.is_nil(dns.addresses("api.com"))
    dns.resolve("api.com")
    assert.same({ "1.1.1.1", "2.2.2.2" }, dns.addresses("api.com"))
    assert.same({ "9.9.9.9" }, dns.addresses("9.9.9.9"))
    assert.is_nil(request.timer.callback)
  end)

  it("tries again later when no timer is available", function()
    init("nameserver 10.0.0.1")
    local time = ngx.now()
    helpers.request({ now = function() return time end, no_timer = true })
    records["api.com/1"] = { { address = "1.1.1.1", ttl = 1 } }
    dns.resolve("api.com")
    time = time + 10
    assert.equal("1.1.1.1", dns.cached("api.com"))
    assert.equal("1.1.1.1", dns.cached("api.com"))
  end)
end)
