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

  it("names its secret", function()
    local conf = plugin.prepare({ url = "http://logs/", format = "datadog", secret = "datadog", batch_size = 10, flush_interval = 1 })
    assert.same({ "datadog" }, plugin.secrets(conf))
  end)
end)
