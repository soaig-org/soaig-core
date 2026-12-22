local tools = require "plugins.mcp.tools"

describe("mcp tools", function()
  local null, empty = tools.json.null, tools.json.decode("[]")

  local function tool(options)
    options.query, options.headers = options.query or {}, options.headers or {}
    options.input_schema = { type = "object", required = options.required }
    options.method = options.method or "GET"
    return tools.prepare(options, options.base_path or "/")
  end

  local function problem(definition, arguments)
    local request, err = tools.request(tool(definition), arguments)
    assert.is_nil(request)
    return err
  end

  it("always describes a tool with the same text", function()
    local definition = { name = "t", description = "d", path = "/", method = "POST", query = {}, headers = {} }
    definition.input_schema = tools.json.decode('{"type":"object","properties":{"b":{"default":[1,null]},"a":{}},"required":[]}')
    assert.equal('{"annotations":{"idempotentHint":false,"readOnlyHint":false},"description":"d","inputSchema":'
      .. '{"properties":{"a":{},"b":{"default":[1,null]}},"required":[],"type":"object"},"name":"t"}', tools.prepare(definition, "/").definition)
  end)

  it("puts the base path before the one of the tool", function()
    assert.equal("/v1/orders/7", tools.request(tool({ path = "/orders/{id}", base_path = "/v1/" }), { id = 7 }).path)
  end)

  it("encodes the arguments of the path", function()
    local request = tools.request(tool({ path = "/{a}/x/{b}" }), { a = "é/?#%", b = 9007199254740991 })
    assert.equal("/%C3%A9%2F%3F%23%25/x/9007199254740991", request.path)
  end)

  it("refuses an argument that leaves its place in the path", function()
    for _, value in ipairs({ "", ".", "..", "../admin", "a/../b", "..\\b", {}, null }) do
      assert.equal("Invalid argument: id", problem({ path = "/{id}" }, { id = value }))
    end
    assert.equal("Invalid argument: id", problem({ path = "/{id}" }, {}))
  end)

  it("builds the query", function()
    local request = tools.request(tool({ path = "/", query = { status = "filter[status]", ids = "id", none = "none", all = "all" } }),
      { status = "open", ids = tools.json.decode('[1,"b",true]'), none = empty, all = null })
    assert.same({ ["filter[status]"] = "open", id = { "1", "b", "true" }, none = {} }, request.query)
  end)

  it("refuses the values that a query cannot hold", function()
    for _, value in ipairs({ "{}", "[{}]", "[null]" }) do
      assert.equal("Invalid argument: q", problem({ path = "/", query = { q = "q" } }, { q = tools.json.decode(value) }))
    end
  end)

  it("refuses a body that cannot be written", function()
    for _, value in ipairs({ '{"n":NaN}', "1e999" }) do
      assert.equal("Invalid argument: b", problem({ path = "/", body = "b" }, { b = tools.json.decode(value) }))
    end
  end)

  it("refuses the headers that would add another one", function()
    assert.equal("Invalid argument: h", problem({ path = "/", headers = { h = "X-H" } }, { h = "a\r\nX-Admin: 1" }))
    assert.same({ ["X-H"] = "false" }, tools.request(tool({ path = "/", headers = { h = "X-H" } }), { h = false }).headers)
  end)

  it("sends any JSON value as the body", function()
    local definition = tool({ path = "/", method = "PUT", body = "body" })
    for _, text in ipairs({ "null", "false", "[]", "{}", '"a"' }) do
      assert.equal(text, tools.request(definition, { body = tools.json.decode(text) }).body)
    end
    assert.is_nil(tools.request(definition, {}).body)
  end)

  it("names the arguments that are unknown or missing", function()
    assert.equal("Unknown argument: x", problem({ path = "/" }, { x = 1 }))
    assert.equal("Missing argument: id", problem({ path = "/{id}", required = { "id" } }, { id = null }))
  end)
end)
