local cjson = require "cjson.safe"
local documents = require "plugins.secret-mask.document"
local metrics = require "soaig.metrics"
local plugin = require "plugins.secret-mask.handler"
local soaig = require "soaig"
local values = require "plugins.secret-mask.values"

describe("secret-mask", function()
  local ALL = { "email", "key", "card" }

  before_each(helpers.reset)
  after_each(helpers.reset)

  local function mask(text)
    return (documents.mask(values.kinds(ALL), text))
  end

  it("leaves the rest of the document byte for byte", function()
    assert.equal('{ "b":[], "a" : {"x":"[EMAIL_1]"},\n"n":1.50, "u":"\\u00e9"}',
      mask('{ "b":[], "a" : {"x":"a@x.fr"},\n"n":1.50, "u":"\\u00e9"}'))
    local same = '{"model":"m","messages":[{"role":"user","content":"Hello \\"you\\" \\\\"}]}'
    assert.equal(same, mask(same))
  end)

  it("reads the texts as the provider does", function()
    assert.equal('["[EMAIL_1]"]', mask('["a\\u0040x.fr"]'))
    assert.equal('["say \\"[EMAIL_1]\\""]', mask('["say \\"a@x.fr\\""]'))
    assert.equal('{"[EMAIL_1]":1,"[EMAIL_2]":2}', mask('{"a@x.fr":1,"b@x.fr":2}'))
  end)

  it("masks numbers, and keeps a valid document", function()
    assert.equal('{"card":"[CARD_1]","at":1766923200000000,"x":0.4111111111111111}',
      mask('{"card":4111111111111111,"at":1766923200000000,"x":0.4111111111111111}'))
    assert.equal("[4111111111111112]", mask("[4111111111111112]"))
  end)

  it("lets the worker serve other requests during a long document", function()
    local pauses = 0
    helpers.request({ sleep = function() pauses = pauses + 1 end })
    mask("[" .. ('"a text",'):rep(5000) .. "1]")
    assert.equal(2, pauses)
  end)

  it("masks a document inside a text", function()
    local masked = mask(cjson.encode({ arguments = '{"card": 4111111111111111, "to": "a\\u0040x.fr"}' }))
    assert.equal('{"card": "[CARD_1]", "to": "[EMAIL_1]"}', cjson.decode(masked).arguments)
    assert.equal('["[see] [EMAIL_1]"]', mask('["[see] a@x.fr"]'))
  end)

  it("keeps the beginning of a conversation that goes on", function()
    local first = '{"messages":[{"role":"user","content":"a@x.fr and b@x.fr"}'
    local start = mask(first .. "]}"):sub(1, -3)
    local longer = mask(first .. ',{"role":"user","content":"c@x.fr or a@x.fr?"}]}')
    assert.equal(start, longer:sub(1, #start))
    assert.is_truthy(longer:find("[EMAIL_3] or [EMAIL_1]?", 1, true))
  end)

  it("leaves the thoughts that the provider signed", function()
    local function message(role)
      return '{"messages":["x",{"role":"' .. role .. '","content":["x",{"type":"thinking","thinking":"ask a@x.fr","signature":"s"}]}]}'
    end
    assert.equal(message("assistant"), mask(message("assistant")))
    assert.not_equal(message("user"), mask(message("user")))
  end)

  it("refuses to go on after an error of the search", function()
    local find, gsub = ngx.re.find, ngx.re.gsub
    finally(function() ngx.re.find, ngx.re.gsub = find, gsub end)
    ngx.re.find = function() return nil, nil, "too long" end
    assert.has_error(function() mask('{"a":"b"}') end)
    ngx.re.find = find
    ngx.re.gsub = function() return nil, nil, "too long" end
    assert.has_error(function() mask('{"a":"a@x.fr"}') end)
  end)

  local function call(body, headers)
    local request = helpers.context({
      method = "POST", body = body, headers = headers,
      var = { http_content_length = body and tostring(#body) },
    })
    plugin.access(plugin.prepare({ types = ALL }))
    return request
  end

  it("changes the body, and counts the values", function()
    call('{"messages":[{"content":"a@x.fr, b@x.fr, a@x.fr"}]}')
    assert.equal('{"messages":[{"content":"[EMAIL_1], [EMAIL_2], [EMAIL_1]"}]}', ngx.req.get_body_data())
    plugin.log()
    assert.same({ email = 2 }, soaig.request.summary().masked)
    metrics.flush()
    assert.matches('soaig_secret_mask_values_total{workspace="default",route="orders",type="email"} 2', metrics.render(), 1, true)
  end)

  it("does nothing without a value or without a body", function()
    call('{"messages":[]}')
    plugin.log()
    assert.is_nil(soaig.request.summary().masked)
    assert.is_nil(call(nil).exited)
  end)

  it("refuses what it cannot read", function()
    for _, body in ipairs({ "a@x.fr", '"a@x.fr"', "\31\139gzip", '{"a":' }) do
      assert.equal(400, call(body).exited)
    end
    assert.equal(400, call(nil, { Upgrade = "WebSocket" }).exited)
    assert.is_nil(call("{}", { Upgrade = "h2c" }).exited)
  end)

  it("refuses a body that is too large", function()
    local request = helpers.context({
      method = "POST", body = "{}", var = { http_content_length = "99" }, max_body_size = 10,
    })
    plugin.access(plugin.prepare({ types = ALL }))
    assert.equal(413, request.exited)
  end)
end)
