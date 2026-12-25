local cjson = require "cjson.safe"
local http = require "soaig.http"
local receiver = require "soaig.receiver"
local secrets = require "soaig.secrets"

describe("receiver", function()
  local sent

  before_each(function()
    sent = nil
    stub(http, "post", function(url, headers, body)
      sent = { url = url, headers = headers, body = body }
      return true
    end)
    stub(secrets, "get", function(workspace, name)
      return name ~= "missing" and workspace .. "/" .. name or nil
    end)
  end)

  after_each(function()
    http.post:revert()
    secrets.get:revert()
    helpers.reset()
  end)

  --- Sends entries with these options, then runs the timer.
  local function send(options, entries)
    local config = { url = "https://logs/", format = "json", batch_size = 10, flush_interval = 1 }
    for name, value in pairs(options) do
      config[name] = value
    end
    local target = receiver.new({
      name = "test", config = config, sourcetype = "soaig:test", attribute = "test",
      time_of = function(entry) return entry.at end,
    })
    local fake = helpers.context({})
    for _, entry in ipairs(entries or { { at = 1767225600.5 } }) do
      target:push(entry)
    end
    fake.timer.callback(false, unpack(fake.timer.arguments))
    return sent.headers
  end

  it("sends a JSON array", function()
    local headers = send({ headers = { ["X-Team"] = "a" } }, { { at = 1 }, { at = 2 } })
    assert.equal("https://logs/", sent.url)
    assert.same({ ["Content-Type"] = "application/json", ["X-Team"] = "a" }, headers)
    assert.same({ { at = 1 }, { at = 2 } }, cjson.decode(sent.body))
  end)

  it("gives each entry an envelope for Splunk", function()
    local entries = { { at = 1.5, host = "a.test", refused = false }, { at = 2 } }
    assert.equal("Splunk default/token", send({ format = "splunk", secret = "token" }, entries).Authorization)
    local events = {}
    for line in sent.body:gmatch("[^\n]+") do
      events[#events + 1] = cjson.decode(line)
    end
    assert.same({
      { time = 1.5, host = "a.test", source = "soaig", sourcetype = "soaig:test", event = { at = 1.5, refused = false } },
      { time = 2, source = "soaig", sourcetype = "soaig:test", event = { at = 2 } },
    }, events)
  end)

  it("puts each entry in a message for Datadog", function()
    assert.equal("default/key", send({ format = "datadog", secret = "key" })["DD-API-KEY"])
    local log = cjson.decode(sent.body)[1]
    assert.same({ "soaig", "soaig", 1767225600500 }, { log.ddsource, log.service, log.timestamp })
    assert.same({ test = { at = 1767225600.5 } }, cjson.decode(log.message))
  end)

  it("puts the token where the receiver wants it", function()
    assert.equal("Bearer default/key", send({ secret = "key" }).Authorization)
    assert.equal("ApiKey default/key", send({ secret = "key", scheme = "ApiKey" }).Authorization)
    assert.equal("default/key", send({ secret = "key", scheme = "none" }).Authorization)
    assert.equal("default/key", send({ secret = "key", header_name = "X-Secret" })["X-Secret"])
  end)

  it("takes the token of the default workspace when no route matched", function()
    local target = receiver.new({
      name = "test", config = { url = "https://logs/", format = "json", secret = "key", batch_size = 10, flush_interval = 1 },
    })
    local fake = helpers.context({})
    ngx.ctx.soaig.route = nil
    target:push({ at = 1 })
    fake.timer.callback(false, unpack(fake.timer.arguments))
    assert.equal("Bearer default/key", sent.headers.Authorization)
  end)

  it("sends without a token that the gateway does not have", function()
    assert.is_nil(send({ secret = "missing" }).Authorization)
  end)
end)
