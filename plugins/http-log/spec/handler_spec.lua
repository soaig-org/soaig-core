local cjson = require "cjson.safe"
local http = require "soaig.http"
local plugin = require "plugins.http-log.handler"

describe("http-log", function()
  local url, headers, body

  before_each(function()
    stub(http, "post", function(...)
      url, headers, body = ...
      return true
    end)
  end)

  after_each(function()
    http.post:revert()
    helpers.reset()
  end)

  it("accepts a configuration saved before the options format and sampling_ratio", function()
    local conf = plugin.prepare({ url = "http://logs/", batch_size = 10, flush_interval = 1 })
    local request = helpers.context({ path = "/orders" })
    plugin.log(conf)
    request.timer.callback(false, unpack(request.timer.arguments))
    assert.equal("/orders", cjson.decode(body)[1].path)
  end)

  it("sends entries without secrets", function()
    local conf = plugin.prepare({ url = "http://logs/", format = "json", headers = { Authorization = "x" }, batch_size = 10, flush_interval = 1 })
    local request = helpers.context({
      path = "/orders", status = 201, consumer = { name = "app" },
      headers = { Authorization = "secret" },
      var = { request_time = "0.010", upstream_addr = "10.0.0.1:80, 10.0.0.2:80", upstream_response_time = "0.001, 0.005" },
    })
    plugin.log(conf)
    request.timer.callback(false, unpack(request.timer.arguments))
    assert.equal("http://logs/", url)
    assert.same({ Authorization = "x", ["Content-Type"] = "application/json" }, headers)
    local entry = cjson.decode(body)[1]
    assert.equal("/orders", entry.path)
    assert.equal(201, entry.status)
    assert.equal("orders", entry.route)
    assert.equal("app", entry.consumer)
    assert.equal("10.0.0.2:80", entry.upstream)
    assert.equal(0.005, entry.upstream_duration)
    assert.is_nil(body:find("secret", 1, true))
  end)

  it("sends the time of the request to Splunk", function()
    local conf = plugin.prepare({ url = "http://logs/", format = "splunk", batch_size = 10, flush_interval = 1 })
    local request = helpers.context({ path = "/orders", start_time = 1767225600.5, var = {} })
    plugin.log(conf)
    request.timer.callback(false, unpack(request.timer.arguments))
    local event = cjson.decode(body)
    assert.same({ 1767225600.5, "soaig:access", "/orders" }, { event.time, event.sourcetype, event.event.path })
  end)

  describe("with a share of the successes", function()
    before_each(function() body = nil end)

    --- The entry of a request with this status, or nil when it is not sent. `draw` takes the
    -- place of chance.
    local function entry_of(ratio, draw, status, context)
      local conf = plugin.prepare({ url = "http://logs/", format = "json", sampling_ratio = ratio, batch_size = 10, flush_interval = 1 })
      local request = helpers.context({ status = status, var = {} })
      for name, value in pairs(context or {}) do
        ngx.ctx.soaig[name] = value
      end
      local chance = stub(math, "random").returns(draw)
      plugin.log(conf)
      chance:revert()
      if request.timer.callback then
        request.timer.callback(false, unpack(request.timer.arguments))
      end
      return body and cjson.decode(body)[1]
    end

    it("sends some of them, with the share that they stand for", function()
      assert.equal(0.1, entry_of(0.1, 0.09, 200).sampling_ratio)
    end)

    it("leaves the others out", function()
      assert.is_nil(entry_of(0.1, 0.1, 200))
      assert.is_nil(entry_of(0, 0, 302))
    end)

    it("sends every error", function()
      local entry = entry_of(0, 0.9, 404)
      assert.equal(404, entry.status)
      assert.is_nil(entry.sampling_ratio)
    end)

    it("sends what a plugin found, and what another service had to answer", function()
      assert.equal(200, entry_of(0, 0.9, 200, { findings = { { finding = "attack" } } }).status)
      body = nil
      assert.equal(200, entry_of(0, 0.9, 200, { failures = { { service = "a", status = 503 } } }).status)
    end)

    it("sends everything by default", function()
      assert.is_nil(entry_of(1, 0.999, 200).sampling_ratio)
      body = nil
      assert.equal(200, entry_of(nil, 0.999, 200).status)
    end)
  end)

  it("names its secret", function()
    local conf = plugin.prepare({ url = "http://logs/", format = "datadog", secret = "datadog", batch_size = 10, flush_interval = 1 })
    assert.same({ "datadog" }, plugin.secrets(conf))
  end)
end)
