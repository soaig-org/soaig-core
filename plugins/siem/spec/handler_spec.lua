local cjson = require "cjson.safe"
local plugin = require "plugins.siem.handler"
local http = require "soaig.http"
local secrets = require "soaig.secrets"
local soaig = require "soaig"

local function configuration(options)
  local config = {
    url = "https://siem/", format = "json", events = { "attack", "unauthorized", "forbidden" },
    batch_size = 10, flush_interval = 1,
  }
  for name, value in pairs(options or {}) do
    config[name] = value
  end
  return config
end

describe("siem", function()
  local sent

  before_each(function()
    sent = nil
    stub(http, "post", function(url, headers, body)
      sent = { url = url, headers = headers, body = body }
      return true
    end)
    stub(secrets, "get", function(_, name) return "token-of-" .. name end)
  end)

  after_each(function()
    http.post:revert()
    secrets.get:revert()
    helpers.reset()
  end)

  --- Runs the log phase of a request, then the timer that sends.
  local function log(options, request)
    local conf = plugin.prepare(configuration(options))
    request = request or {}
    local fake = helpers.context({
      path = "/orders", status = request.status, method = request.method, start_time = 1767225600.5,
      consumer = request.consumer, var = { host = "api.example.com", request_id = "r-1" },
    })
    fake.ctx.soaig.accepted = request.sent
    fake.ctx.soaig.annotations = request.annotations
    for _, found in ipairs(request.findings or {}) do
      soaig.findings.note(found)
    end
    plugin.log(conf)
    if fake.timer.callback then
      fake.timer.callback(false, unpack(fake.timer.arguments))
    end
    return sent and options and options.format == "splunk" and cjson.decode(sent.body) or sent and cjson.decode(sent.body)[1]
  end

  local attack = {
    finding = "attack", refused = true, score = 5,
    rules = { { id = 942100, message = "SQL Injection", fields = { "ARGS:id" } } },
  }

  it("describes an attack that was refused", function()
    local event = log(nil, {
      status = 403, findings = { attack }, consumer = { name = "shop" }, annotations = { country = "FR" },
    })
    assert.equal("https://siem/", sent.url)
    assert.is_nil(sent.headers.Authorization)
    assert.equal(4002, event.class_uid)
    assert.equal(400203, event.type_uid)
    assert.equal(1767225600500, event.time)
    assert.equal(3, event.severity_id)
    assert.is_true(event.is_alert)
    assert.same({ 2, 2 }, { event.action_id, event.disposition_id })
    assert.same({ ip = "192.0.2.1", location = { country = "FR" } }, event.src_endpoint)
    assert.same({ hostname = "api.example.com", path = "/orders" }, event.http_request.url)
    assert.equal(403, event.http_response.code)
    assert.same({ uid = "942100", name = "SQL Injection" }, event.firewall_rule)
    assert.equal("r-1", event.metadata.uid)
    assert.same({ "default", "orders", "shop", 5 }, {
      event.unmapped.workspace, event.unmapped.route, event.unmapped.consumer, event.unmapped.score,
    })
  end)

  it("tells an attack that went through from one that was refused later", function()
    local detected = { finding = "attack", refused = false }
    local event = log(nil, { status = 200, sent = true, findings = { detected } })
    assert.same({ 3, 15 }, { event.action_id, event.disposition_id })
    assert.is_nil(event.firewall_rule)
    assert.equal(2, log(nil, { status = 401, findings = { detected } }).action_id)
    -- An answer of the cache is not a refusal.
    assert.equal(3, log(nil, { status = 200, findings = { detected } }).action_id)
  end)

  it("sends the accesses that the gateway refused, not those of the service", function()
    local event = log(nil, { status = 401, method = "PROPFIND" })
    assert.equal("unauthorized", event.metadata.event_code)
    assert.same({ 99, "PROPFIND", 2, false }, { event.activity_id, event.activity_name, event.severity_id, event.is_alert })
    assert.is_nil(event.http_request.http_method)
    assert.equal("forbidden", log(nil, { status = 403 }).metadata.event_code)
    sent = nil
    assert.is_nil(log(nil, { status = 401, sent = true }))
    assert.is_nil(log(nil, { status = 404 }))
  end)

  it("sends only the events that are wanted", function()
    local banned = { finding = "banned", refused = true }
    assert.is_nil(log(nil, { status = 403, findings = { banned } }))
    assert.is_nil(log({ events = { "attack" } }, { status = 403 }))
    assert.equal("banned", log({ events = { "banned" } }, { status = 403, findings = { banned } }).metadata.event_code)
    -- An attack that nobody wants to see does not hide the wrong key.
    local detected = { finding = "attack", refused = false }
    assert.equal("unauthorized", log({ events = { "unauthorized" } }, { status = 401, findings = { detected } }).metadata.event_code)
  end)

  it("wraps the events for Splunk", function()
    local envelope = log({ format = "splunk", secret = "splunk" }, { status = 401 })
    assert.equal("Splunk token-of-splunk", sent.headers.Authorization)
    assert.same({ 1767225600.5, "ocsf:soaig" }, { envelope.time, envelope.sourcetype })
    assert.equal(4002, envelope.event.class_uid)
  end)

  it("puts the events under ocsf for Datadog", function()
    local entry = log({ format = "datadog", secret = "datadog" }, { status = 401 })
    assert.equal("token-of-datadog", sent.headers["DD-API-KEY"])
    assert.equal(4002, cjson.decode(entry.message).ocsf.class_uid)
  end)

  it("names its secret", function()
    assert.same({ "splunk" }, plugin.secrets({ secret = "splunk" }))
    assert.same({}, plugin.secrets({}))
  end)
end)
