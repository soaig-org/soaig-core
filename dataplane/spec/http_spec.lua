local real_dns = require "soaig.dns"

describe("http client", function()
  local client, calls, http

  setup(function()
    package.loaded["resty.http"] = { new = function() return client end }
    http = helpers.fresh("soaig.http")
    package.loaded["resty.http"] = nil
    package.loaded["soaig.http"] = nil
  end)

  before_each(function()
    calls = {}
    stub(real_dns, "resolve", function(host)
      if host == "unknown" then
        return nil, "no address found"
      end
      return "192.0.2.9"
    end)
    client = {
      parse_uri = function(_, url)
        local scheme, host, port, path = url:match("^(%w+)://([%w.]+):?(%d*)(.*)$")
        if not scheme then
          return nil, "bad uri"
        end
        return { scheme, host, tonumber(port) or (scheme == "https" and 443 or 80), path }
      end,
      set_timeout = function(_, value) calls.timeout = value end,
      connect = function(_, options) calls.connect = options; return true end,
      request = function(_, options)
        calls.request = options
        return { status = 200, headers = { A = "1" }, read_body = function() return "ok" end }
      end,
      set_keepalive = function() calls.kept = true end,
      close = function() calls.closed = true end,
    }
  end)

  after_each(function()
    real_dns.resolve:revert()
  end)

  it("resolves the name itself and checks the certificate", function()
    assert.same({ status = 200, headers = { A = "1" }, body = "ok" }, http.request("https://api.test/keys?a=b"))
    assert.equal("192.0.2.9", calls.connect.host)
    assert.equal("api.test", calls.connect.ssl_server_name)
    assert.is_true(calls.connect.ssl_verify)
    assert.same({ method = "GET", path = "/keys?a=b", headers = { Host = "api.test", ["User-Agent"] = "soaig" } }, calls.request)
    assert.is_true(calls.kept)
  end)

  it("sends options", function()
    http.request("http://api.test:8080/", { method = "POST", body = "x", timeout = 10, headers = { B = "2" } })
    assert.equal(10, calls.timeout)
    assert.same({ Host = "api.test:8080", ["User-Agent"] = "soaig", B = "2" }, calls.request.headers)
    assert.equal("x", calls.request.body)
  end)

  it("uses another name, and closes the connection when asked", function()
    http.request("https://10.0.0.1/", { host = "api.test", keepalive = false })
    assert.equal("api.test", calls.connect.ssl_server_name)
    assert.equal("api.test", calls.request.headers.Host)
    assert.is_nil(calls.kept)
    assert.is_true(calls.closed)
  end)

  it("closes the connection without reading the body when asked", function()
    client.request = function()
      return { status = 200, headers = {}, read_body = function() error("the body is read") end }
    end
    assert.same({ status = 200, headers = {} }, http.request("http://api.test/", { ignore_body = true }))
    assert.is_nil(calls.kept)
    assert.is_true(calls.closed)
  end)

  it("reaches a server of this machine by its socket", function()
    http.request("http://waf/path", { socket = "/tmp/waf.sock" })
    assert.equal("unix:/tmp/waf.sock", calls.connect.host)
    assert.equal("unix:/tmp/waf.sock", calls.connect.pool)
    assert.equal("/path", calls.request.path)
    assert.equal("waf", calls.request.headers.Host)
    assert.is_true(calls.kept)
  end)

  it("makes the requests wait rather than fill the queue of a socket", function()
    http.request("http://waf/path", { socket = "/tmp/waf.sock" })
    -- The 4096 connections that Linux lets wait, shared by 32 workers.
    assert.is_true(calls.connect.pool_size <= 4096 / 32)
    -- More than a worker can hold, so that only the timeout refuses a request.
    assert.is_true(calls.connect.backlog > 65535)
  end)

  it("posts documents", function()
    local status = 204
    client.request = function(_, options)
      calls.request = options
      return { status = status, read_body = function() return "" end }
    end
    assert.is_true(http.post("http://api.test/", { A = "1" }, "{}"))
    assert.equal("POST", calls.request.method)
    status = 401
    assert.same({ nil, "status 401", true }, { http.post("http://api.test/", {}, "{}") })
    for _, temporary in ipairs({ 408, 429, 503 }) do
      status = temporary
      assert.same({ nil, "status " .. status, false }, { http.post("http://api.test/", {}, "{}") })
    end
    assert.same({ nil, "bad uri" }, { http.post("nothing", {}, "{}") })
  end)

  it("reports failures", function()
    assert.same({ nil, "bad uri" }, { http.request("nothing") })
    assert.same({ nil, "cannot resolve unknown: no address found" }, { http.request("http://unknown/") })
    client.request = function() return nil, "closed" end
    assert.same({ nil, "closed" }, { http.request("http://api.test/") })
    assert.is_true(calls.closed)
    client.request = function()
      return { status = 200, read_body = function() return nil, "timeout" end }
    end
    assert.same({ nil, "timeout" }, { http.request("http://api.test/") })
    client.connect = function() return nil, "refused" end
    assert.same({ nil, "refused" }, { http.request("http://api.test/") })
  end)
end)
