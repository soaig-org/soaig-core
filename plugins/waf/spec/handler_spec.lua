local cjson = require "cjson.safe"
local plugin = require "plugins.waf.handler"
local soaig = require "soaig"

describe("waf", function()
  local sent, answer, failure, request

  before_each(function()
    helpers.reset()
    sent, answer, failure = nil, { status = 0, score = 0, incomplete = false, rules = {} }, nil
    stub(soaig.http, "request", function(_, options)
      sent = options
      if failure then
        return nil, failure
      end
      return { status = answer.http or 200, body = answer.text or cjson.encode(answer) }
    end)
    stub(soaig.metrics, "inc")
    stub(soaig.findings, "record")
  end)

  after_each(function()
    soaig.http.request:revert()
    soaig.metrics.inc:revert()
    soaig.findings.record:revert()
    helpers.reset()
  end)

  local function access(options, incoming)
    local conf = {
      mode = "block", paranoia_level = 1, threshold = 5, exceptions = {}, rules = {}, max_body_size = 10,
      on_large_body = "refuse", on_failure = "refuse", timeout = 2000,
    }
    for name, value in pairs(options or {}) do
      conf[name] = value
    end
    incoming = incoming or {}
    incoming.var = incoming.var or {}
    incoming.var.request = "POST /orders?a=%27 HTTP/1.1"
    incoming.var.request_id = "42"
    if incoming.body then
      incoming.var.http_content_length = tostring(incoming.length or #incoming.body)
    end
    request = helpers.context(incoming)
    plugin.access(plugin.prepare(conf))
    return request.exited, request.exited and cjson.decode(request.body()).error.code
  end

  local function result()
    return soaig.metrics.inc.calls[1].vals[2]:match('^workspace="default",route="orders",finding="(%w+)",refused="(%w+)"$')
  end

  local attack = { status = 403, score = 5, incomplete = false, rules = { { id = 942100, message = "SQL", fields = { "ARGS:a" } } } }

  it("sends the request as it came", function()
    assert.is_nil(access({ exceptions = { { rule = 942100, field = "ARGS:a" } } },
      { path = "/orders", body = "a\n\nb", headers = { Host = "api.test", Cookie = { "a=1", "b=2" } } }))
    local head, body = sent.body:match("^(.-)\n\n(.*)$")
    local lines = {}
    for line in head:gmatch("[^\n]+") do
      lines[#lines + 1] = line
    end
    assert.equal("POST /orders?a=%27 HTTP/1.1", table.remove(lines, 1))
    table.sort(lines)
    assert.same({ "cookie: a=1", "cookie: b=2", "host: api.test" }, lines)
    assert.equal("a\n\nb", body)
    assert.equal("/tmp/soaig/waf.sock", sent.socket)
    assert.equal(2000, sent.timeout)
    assert.equal("/orders", sent.headers["Soaig-Path"])
    assert.same(
      { paranoia_level = 1, threshold = 5, timeout = 2000, exceptions = { { rule = 942100, field = "ARGS:a" } } },
      cjson.decode(sent.headers["Soaig-Settings"])
    )
    assert.same({ "none", "false" }, { result() })
    access()
    assert.is_nil(sent.headers["Soaig-Settings"]:find("exceptions"))
    assert.is_nil(sent.headers["Soaig-Settings"]:find("rules"))
    local rules = { { name = "coupon", field = "ARGS:coupon", pattern = "^FREE", score = 5 } }
    access({ rules = rules })
    assert.same(rules, cjson.decode(sent.headers["Soaig-Settings"]).rules)
    assert.is_nil(soaig.request.summary().waf)
    assert.same({}, request.logs)
  end)

  it("blocks an attack", function()
    answer = attack
    assert.same({ 403, "request_blocked" }, { access() })
    assert.same({ "attack", "true" }, { result() })
  end)

  it("only reports an attack in the mode detect", function()
    answer = attack
    assert.is_nil(access({ mode = "detect" }))
    assert.same({ "attack", "false" }, { result() })
    local entry = { finding = "attack", refused = false, score = 5, rules = attack.rules }
    assert.same(entry, soaig.request.summary().waf)
    assert.same(entry, soaig.findings.record.calls[1].vals[2])
    assert.same({ request_id = "42", workspace = "default", route = "orders", waf = entry },
      cjson.decode(request.logs[1].message:match("^waf: (.*)$")))
  end)

  it("refuses a body that cannot be read", function()
    answer = { status = 400, score = 0, incomplete = false, rules = {} }
    assert.same({ 400, "bad_request" }, { access() })
    assert.is_nil(access({ mode = "detect" }))
  end)

  it("refuses a body that is too large to be inspected", function()
    local large = { body = "12345678901" }
    assert.same({ 413, "request_too_large" }, { access({}, large) })
    assert.same({ "incomplete", "true" }, { result() })
    assert.is_nil(access({ on_large_body = "pass" }, large))
    assert.is_nil(access({ mode = "detect" }, large))
    -- The rest of the request is inspected.
    assert.equal("\n\n", sent.body:sub(-2))
    answer = attack
    assert.same({ 403, "request_blocked" }, { access({ on_large_body = "pass" }, large) })
  end)

  it("refuses a body that the engine does not read to the end", function()
    answer = { status = 0, score = 0, incomplete = true, rules = {} }
    assert.same({ 413, "request_too_large" }, { access({}, { body = "[1]" }) })
    assert.is_nil(access({ on_large_body = "pass" }, { body = "[1]" }))
  end)

  it("refuses a body of unknown length", function()
    assert.same({ 413, "request_too_large" },
      { access({}, { http_version = 2, read_body = function() error("unknown length") end }) })
  end)

  it("refuses the requests when the engine does not answer", function()
    failure = "timeout"
    assert.same({ 503, "waf_unavailable" }, { access() })
    assert.same({ "failed", "true" }, { result() })
    assert.matches("timeout", request.logs[1].message)
    assert.same({ finding = "failed", refused = true }, soaig.findings.record.calls[1].vals[2])
    assert.is_nil(access({ on_failure = "pass" }))
    assert.is_nil(access({ mode = "detect" }))
  end)

  it("starts the engine when a configuration uses it", function()
    local written
    local pipe = { write = function(_, text) written = text end, close = function() end }
    local open = stub(io, "open", function(path, mode)
      return path == "/tmp/soaig/waf.start" and mode == "r+" and pipe or nil
    end)
    plugin.prepare({ exceptions = {}, rules = {} })
    open:revert()
    assert.equal("\n", written)
  end)

  it("does not trust an answer that it does not understand", function()
    answer = { http = 500, text = "no" }
    assert.same({ 503, "waf_unavailable" }, { access() })
    answer = { text = "{" }
    assert.same({ 503, "waf_unavailable" }, { access() })
  end)
end)
