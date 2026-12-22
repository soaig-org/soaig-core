local cjson = require "cjson.safe"
local json = require "plugins.llm-proxy.json"

describe("llm-proxy JSON", function()
  local function change(text, values)
    return json.change(text, json.fields(text), values)
  end

  it("replaces a field and nothing else", function()
    assert.equal('{ "tools": [], "model":"b", "x":{"model":"a"}}',
      change('{ "tools": [], "model": "a" , "x":{"model":"a"}}', { model = '"b"' }))
    assert.equal('{"model":"b"}', change('{"mod\\u0065l":"a"}', { model = '"b"' }):gsub("mod\\u0065l", "model"))
  end)

  it("adds a field at the start", function()
    assert.equal('\n{"n":1,"model":"a"}', change('\n{"model":"a"}', { n = "1" }))
  end)

  it("changes several fields at once", function()
    local text = change('{"a":1,"b":[1,{"a":2}],"c":"x"}', { a = '"long value"', c = "null", d = "true" })
    assert.same({ a = "long value", b = { 1, { a = 2 } }, c = cjson.null, d = true }, cjson.decode(text))
  end)

  it("is not lost in texts", function()
    local text = cjson.encode({ messages = { { content = '"}],{ \\" "model":"x", \\\\' } }, model = "a" })
    local expected = cjson.decode(text)
    expected.model = "b"
    assert.same(expected, cjson.decode(change(text, { model = '"b"' })))
  end)

  it("refuses a field that is there twice", function()
    assert.is_nil(json.fields('{"model":"a","x":{},"model":"b"}'))
    assert.is_nil(json.fields('{"model":"a","mod\\u0065l":"b"}'))
    assert.same({}, json.fields("{}"))
  end)

  it("does not read a list as an object", function()
    assert.is_nil(json.fields('["a","b"]'))
  end)

  it("always ends, even on a text that is not JSON", function()
    assert.is_table(json.fields('{"a":"b'))
    assert.is_table(json.fields('{"a":[1'))
  end)
end)
