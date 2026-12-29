local cjson = require("cjson.safe").new()
cjson.decode_array_with_array_mt(true)
local handler = require "plugins.request-validator.handler"

local DOCUMENT = [[{
  "openapi": "3.0.3",
  "servers": [{ "url": "https://{host}/{version}/", "variables": { "host": { "default": "api.test" }, "version": { "default": "v1" } } }],
  "components": {
    "securitySchemes": { "key": { "type": "apiKey", "in": "query", "name": "api_key" }, "basic": { "type": "http" } },
    "parameters": { "Limit": { "name": "limit", "in": "query", "schema": { "type": "integer", "maximum": 100 } } },
    "schemas": { "Order": {
      "type": "object", "required": ["id", "quantity"], "additionalProperties": false,
      "properties": { "id": { "type": "string", "readOnly": true }, "quantity": { "type": "integer", "minimum": 1 } }
    } }
  },
  "paths": {
    "/orders": {
      "parameters": [{ "name": "limit", "in": "query", "schema": { "type": "string" } },
        { "name": "X-Tenant", "in": "header", "schema": { "type": "integer" } }],
      "get": { "parameters": [
        { "$ref": "#/components/parameters/Limit" },
        { "name": "open", "in": "query", "schema": { "type": "boolean" } },
        { "name": "note", "in": "query", "allowEmptyValue": true, "schema": { "type": "integer" } },
        { "name": "status", "in": "query", "schema": { "type": "array", "items": { "enum": ["new", "sent"] } } },
        { "name": "ids", "in": "query", "explode": false, "schema": { "type": "array", "items": { "type": "integer" } } },
        { "name": "tags", "in": "query", "style": "pipeDelimited", "explode": false, "schema": { "type": "array", "maxItems": 2 } },
        { "name": "page", "in": "query", "schema": { "type": "object", "properties": { "size": { "type": "integer" }, "flag": { "type": "boolean" } } } },
        { "name": "filter", "in": "query", "style": "deepObject", "schema": { "type": "object", "properties": { "min": { "type": "number" } } } },
        { "name": "point", "in": "query", "explode": false, "schema": { "type": "object", "properties": { "x": { "type": "integer" } } } },
        { "name": "where", "in": "query", "content": { "application/json": { "schema": { "type": "object" } } } },
        { "name": "level", "in": "query", "schema": { "anyOf": [{ "enum": [1, 2] }, { "const": "all" }] } },
        { "name": "session", "in": "cookie", "schema": { "type": "string", "minLength": 3 } },
        { "name": "X-Range", "in": "header", "explode": true, "schema": { "type": "object", "properties": { "from": { "type": "integer" } } } },
        { "name": "Authorization", "in": "header", "required": true, "schema": { "type": "string" } }
      ] },
      "post": { "requestBody": { "required": true, "content": {
        "application/json; charset=utf-8": { "schema": { "$ref": "#/components/schemas/Order" } },
        "text/*": {}
      } } }
    },
    "/orders/mine": { "get": {} },
    "/orders/{id}": {
      "parameters": [{ "name": "id", "in": "path", "required": true, "schema": { "type": "integer" } }],
      "get": {}, "delete": { "parameters": [{ "name": "reason", "in": "query", "required": true, "schema": {} }] }
    },
    "/files/{name}.{type}": { "get": { "parameters": [
      { "name": "name", "in": "path", "required": true, "schema": { "pattern": "^[a-z +]+$" } },
      { "name": "type", "in": "path", "required": true, "schema": { "enum": ["pdf"] } }
    ] } },
    "/matrix/{id}": { "get": { "parameters": [{ "name": "id", "in": "path", "style": "matrix", "schema": {} }] } },
    "/moved": { "$ref": "other.yaml#/moved" },
    "/lost": { "post": { "parameters": [{ "$ref": "#/components/parameters/None" }] }, "put": { "requestBody": { "$ref": "body.yaml" } } },
    "/open": { "get": { "parameters": [{ "name": "any", "in": "query", "schema": { "type": "object", "additionalProperties": { "type": "string" } } }] } },
    "/any": { "put": { "requestBody": { "content": { "*/*": { "schema": { "type": "object", "patternProperties": { "^(a+)+$": {} } } } } } } },
    "/{a}{b}": { "get": {} },
    "/café": { "get": {} },
    "x-note": {}
  }
}]]

describe("request-validator", function()
  after_each(helpers.reset)

  local function prepare(changes)
    local config = { mode = "block", document = cjson.decode(DOCUMENT), on_unknown_operation = "refuse", on_unknown_query = "pass", max_body_size = 500 }
    for name, value in pairs(changes or {}) do
      config[name] = value
    end
    return handler.prepare(config)
  end

  local conf = prepare()

  local function send(method, path, options, other)
    options = options or {}
    options.method, options.path, options.var = method, "/v1" .. path, { http_content_length = #(options.body or "") }
    options.max_body_size = 10 ^ 7
    local request = helpers.context(options)
    handler.access(other or conf)
    return request
  end

  local function message(request)
    local answer = cjson.decode(request.body())
    return answer and answer.error.message
  end

  local function json(method, path, body, other)
    return send(method, path, { body = body, headers = { ["Content-Type"] = "application/JSON; charset=utf-8" } }, other)
  end

  it("lets through what the document describes", function()
    for _, args in ipairs({
      {}, { limit = "100" }, { limit = "1e1" }, { open = "false" }, { note = true }, { status = "new" }, { status = { "new", "sent" } },
      { ids = "1,2" }, { ids = { "1", "2" } }, { tags = "a|b" }, { size = "10", flag = "false" }, { ["filter[min]"] = "1.5" }, { point = "x,1" },
      { where = '{"a":1}' }, { level = "1" }, { level = "all" }, { unknown = "1" },
    }) do
      local request = send("GET", "/orders", { args = args })
      assert.is_nil(request.exited, cjson.encode(args) .. request.body())
      assert.is_nil(request.ctx.soaig.annotations)
    end
    for _, path in ipairs({ "/orders/mine", "/orders/42", "/files/annual%20report.pdf", "/files/a+b.pdf", "/open", "/caf%C3%A9" }) do
      assert.is_nil(send("GET", path).exited, path)
    end
    assert.is_nil(send("HEAD", "/orders").exited)
    assert.is_nil(send("GET", "/orders", { headers = { Cookie = "a=1; b; session=abc", ["X-Tenant"] = "4", ["X-Range"] = "from=1" } }).exited)
  end)

  it("refuses the parameters that do not suit", function()
    for expected, options in pairs({
      ["query.limit must be at most 100."] = { args = { limit = "101" } },
      ["query.limit must be of type integer."] = { args = { limit = "ten" } },
      ["query.limit must be of type integer. "] = { args = { limit = { "1", "2" } } },
      ["query.limit must be of type integer.  "] = { args = { limit = true } },
      ["query.open must be of type boolean."] = { args = { open = "yes" } },
      ["query.status[1] is not one of the values of the document."] = { args = { status = { "new", true } } },
      ["query.ids[1] must be of type integer."] = { args = { ids = "1,x" } },
      ["query.tags must have at most 2 items."] = { args = { tags = "a|b|c" } },
      ["query.page.size must be of type integer."] = { args = { size = "x" } },
      ["query.filter.min must be of type number."] = { args = { ["filter[min]"] = "x" } },
      ["query.point.x must be of type integer."] = { args = { point = "x,a" } },
      ["query.point must be of type object."] = { args = { point = "x" } },
      ["query.point must be of type object. "] = { args = { point = { "x,1", "x,2" } } },
      ["query.where must be of type object."] = { args = { where = "{" } },
      ["query.where must be of type object. "] = { args = { where = { "{}", "{}" } } },
      ["query.level does not match any of the forms of the document."] = { args = { level = "3" } },
      ["cookie.session must have at least 3 characters."] = { headers = { Cookie = "a=1; session = a" } },
      ["cookie.session must be of type string."] = { headers = { Cookie = "session=abc; session=a; session=abc" } },
      ["cookie.session must be of type string. "] = { headers = { Cookie = { "session=abc", "session=a" } } },
      ["header.X-Tenant must be of type integer."] = { headers = { ["X-Tenant"] = { "1", "2" } } },
      ["header.X-Range.from must be of type integer."] = { headers = { ["X-Range"] = "from=a" } },
    }) do
      local request = send("GET", "/orders", options)
      assert.equal(400, request.exited, expected)
      assert.equal((expected:gsub(" +$", "")), message(request))
    end
    assert.equal("path.id must be of type integer.", message(send("GET", "/orders/abc")))
    assert.equal("query.reason is required.", message(send("DELETE", "/orders/1")))
    assert.equal("path.type is not one of the values of the document.", message(send("GET", "/files/a.b.pdf")))
  end)

  it("refuses the unknown query parameters when asked to", function()
    local strict = prepare({ on_unknown_query = "refuse" })
    for _, name in ipairs({ "limit", "api_key", "size", "filter[min]" }) do
      assert.is_nil(send("GET", "/orders", { args = { [name] = "1" } }, strict).exited, name)
    end
    assert.is_nil(send("GET", "/open", { args = { anything = "1" } }, strict).exited)
    local request = send("GET", "/orders", { args = { debug = "1" } }, strict)
    assert.equal('query has an unknown parameter: "debug".', message(request))
    assert.same({ finding = "parameter", operation = "GET /orders", place = "query", message = "has an unknown parameter" },
      request.ctx.soaig.annotations.validation)
  end)

  it("refuses the unknown operations", function()
    for _, path in ipairs({ "", "/none", "/orders/", "/orders/1/items", "/ab" }) do
      local request = send("GET", path)
      assert.equal(404, request.exited, path)
      assert.equal("request is not in the document of the API.", message(request))
    end
    local request = send("PUT", "/orders/1")
    assert.same({ 405, "DELETE, GET, HEAD" }, { request.exited, request.header.Allow })
    -- "/orders/mine" is also an order.
    assert.equal("path.id must be of type integer.", message(send("DELETE", "/orders/mine")))
    request = send("GET", "/none", {}, prepare({ on_unknown_operation = "pass" }))
    assert.is_nil(request.exited)
    assert.is_nil(request.ctx.soaig.annotations)
  end)

  it("puts the paths after the base path", function()
    local moved = prepare({ base_path = "/v1/shop/" })
    assert.is_nil(send("GET", "/shop/orders", {}, moved).exited)
    assert.equal(404, send("GET", "/orders", {}, moved).exited)
    local document = cjson.decode(DOCUMENT)
    document.servers = nil
    assert.equal(404, send("GET", "/orders", {}, prepare({ document = document })).exited)
  end)

  it("checks the JSON bodies", function()
    assert.is_nil(json("POST", "/orders", '{"quantity":2}').exited)
    assert.is_nil(json("PUT", "/any", "{}").exited)
    for body, expected in pairs({
      ['{"quantity":0}'] = "body.quantity must be at least 1.",
      ['{"quantity":1,"admin":true}'] = 'body has an unknown field: "admin".',
      ['{"quantity":1,"' .. ("x"):rep(101) .. '":1}'] = "body has an unknown field.",
      ['{"quantity":1,"quantity":0}'] = "body has the same field twice.",
      ["quantity=1"] = "body is not a JSON document.",
    }) do
      local request = json("POST", "/orders", body)
      assert.equal(400, request.exited)
      assert.equal(expected, message(request))
    end
    local request = json("PUT", "/any", '{"' .. ("a"):rep(60) .. '!":1}')
    assert.equal("request holds a text that cannot be compared with its expression.", message(request))
    assert.equal(413, json("POST", "/orders", '{"quantity":1' .. (" "):rep(500) .. "}").exited)
  end)

  it("checks the types of the bodies", function()
    assert.equal("body is required.", message(send("POST", "/orders")))
    assert.is_nil(send("POST", "/orders", { body = ("x"):rep(600), headers = { ["Content-Type"] = "text/plain" } }).exited)
    assert.is_nil(send("POST", "/orders", { body = "x", headers = { ["Content-Type"] = 'text/plain; note="a,b"' } }).exited)
    for _, headers in ipairs({
      {}, { ["Content-Type"] = "application/xml" }, { ["Content-Type"] = { "text/plain", "application/json" } },
      { ["Content-Type"] = "text/plain,application/json" }, { ["Content-Type"] = 'text/plain; note="a, application/json' },
    }) do
      assert.equal(415, send("POST", "/orders", { body = "x", headers = headers }).exited)
    end
    assert.equal(415, json("GET", "/orders", "{}").exited)
  end)

  it("tells what it cannot check, and refuses it", function()
    local request = send("GET", "/matrix/1")
    assert.equal(500, request.exited)
    assert.equal("The gateway cannot check this request.", message(request))
    assert.equal("the style matrix is not supported", request.ctx.soaig.annotations.validation.message)
    assert.equal("request-validator: GET /matrix/{id} cannot be checked: the style matrix is not supported", request.logs[1].message)
  end)

  it("does not guess what a missing reference said", function()
    for path, method in pairs({ ["/moved"] = "PATCH", ["/lost"] = "POST" }) do
      local request = send(method, path)
      assert.equal(500, request.exited)
      assert.truthy(request.ctx.soaig.annotations.validation.message:find("is not in the document", 1, true))
    end
    assert.equal(500, send("PUT", "/lost").exited)
  end)

  it("only writes what it finds in the mode detect", function()
    local request = json("POST", "/orders", '{"quantity":1,"admin":true}', prepare({ mode = "detect" }))
    assert.is_nil(request.exited)
    assert.same({ finding = "body", operation = "POST /orders", place = "body", message = "has an unknown field" },
      request.ctx.soaig.annotations.validation)
  end)
end)
