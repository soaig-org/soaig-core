local cjson = require("cjson.safe").new()
cjson.decode_array_with_array_mt(true)
local schemas = require "plugins.request-validator.schema"
local values = require "plugins.request-validator.values"

describe("request-validator schemas", function()
  local function check(schema, value, document)
    local run = schemas.start()
    local source = type(schema) == "string" and cjson.decode(schema) or schema
    local found = schemas.compile(document or {}, source)(assert(cjson.decode("[" .. value .. "]"))[1], run)
    return found and found.place .. " " .. found.message, run, found
  end

  --- Values that a schema accepts, then those that it refuses.
  local RULES = {
    { '{"type":"integer"}', { "1", "1.0", "-3" }, { "1.5", '"1"', "null", "true", "[]" } },
    { '{"type":["string","null"]}', { '"a"', "null" }, { "1", "{}" } },
    { '{"type":"array"}', { "[]", "[1]" }, { "{}" } },
    { '{"type":"object"}', { "{}", '{"a":1}' }, { "[]" } },
    { '{"type":"string","nullable":true,"enum":["a"]}', { "null", '"a"' }, { '"b"' } },
    { '{"enum":[1,0,"a",null,{"x":[1,2],"y":2}]}', { "1.0", "-0", "null", '{"y":2,"x":[1,2]}' }, { '"1"', '{"x":[2,1],"y":2}' } },
    { '{"const":false}', { "false" }, { "true", "0" } },
    { '{"minimum":1,"maximum":3}', { "1", "3", '"text"' }, { "0", "4" } },
    { '{"minimum":1,"exclusiveMinimum":true,"maximum":3,"exclusiveMaximum":true}', { "2" }, { "1", "3" } },
    { '{"minimum":1,"exclusiveMinimum":false}', { "1" }, { "0" } },
    { '{"exclusiveMinimum":1,"exclusiveMaximum":3}', { "2" }, { "1", "3" } },
    { '{"multipleOf":0.01}', { "19.99", "0" }, { "0.005" } },
    { '{"minLength":2,"maxLength":3}', { '"éà"', '"abc"', "1" }, { '"é"', '"abcd"' } },
    { '{"pattern":"^[a-z$]+$"}', { '"a$"' }, { '"a\\n"', '"A"' } },
    { '{"pattern":"^\\\\u00e9\\\\d$"}', { '"é1"' }, { '"e1"' } },
    { '{"pattern":"^(a+)+$"}', { '"aaa"' }, { '"' .. ("a"):rep(60) .. '!"' } },
    { '{"format":"date"}', { '"2024-02-29"', '"2026-12-31"', "1" }, { '"2026-02-29"', '"1900-02-29"', '"2026-13-01"', '"2026-04-31"', '"x"' } },
    { '{"format":"date-time"}', { '"2026-12-28T10:00:00Z"', '"2026-12-28T10:00:00.123+01:00"' },
      { '"2026-12-28T10:00:00"', '"2026-12-28"', '"2026-12-28T24:00:00Z"', '"2026-12-28T10:00:00+24:00"', '"2026-02-30T10:00:00Z"' } },
    { '{"format":"uuid"}', { '"2eb8aa08-aa98-11ea-b4aa-73b441d16380"' }, { '"2eb8aa08aa9811eab4aa73b441d16380"' } },
    { '{"format":"ipv4"}', { '"192.0.2.1"' }, { '"192.0.2"', '"::1"' } },
    { '{"format":"ipv6"}', { '"::1"' }, { '"192.0.2.1"', '"::1\\u0000"' } },
    { '{"format":"int32"}', { "2147483647" }, { "2147483648" } },
    { '{"format":"color"}', { '"anything"' }, {} },
    { '{"minItems":1,"maxItems":2,"uniqueItems":true}', { "[1]", "[1,2]", '"text"' }, { "[]", "[1,2,3]", "[1,1]" } },
    { '{"uniqueItems":false}', { "[1,1]" }, {} },
    { '{"items":{"type":"integer"}}', { "[1]", "{}" }, { '[1,"a"]' } },
    { '{"prefixItems":[{"type":"integer"}],"items":false}', { "[1]" }, { "[1,2]", '["a"]' } },
    { '{"prefixItems":[{"type":"integer"}]}', { '[1,"a"]' }, { '["a"]' } },
    { '{"contains":{"const":1},"maxContains":1}', { "[2,1]", "{}" }, { "[2]", "[1,1]" } },
    { '{"minProperties":1,"maxProperties":1}', { '{"a":1}' }, { "{}", '{"a":1,"b":2}' } },
    { '{"required":["a"]}', { '{"a":null}', "1" }, { "{}" } },
    { '{"required":true}', { "{}" }, {} },
    { '{"required":["id","name"],"properties":{"id":{"readOnly":true}}}', { '{"name":"x"}' }, { '{"id":1}' } },
    { '{"properties":{"a":{"type":"integer"}},"additionalProperties":false}', { '{"a":1}', "[]" }, { '{"a":""}', '{"b":1}' } },
    { '{"additionalProperties":{"type":"integer"}}', { '{"b":1}' }, { '{"b":""}' } },
    { '{"patternProperties":{"^x-":{"type":"integer"}},"additionalProperties":false}', { '{"x-a":1}' }, { '{"x-a":""}', '{"y":1}' } },
    { '{"patternProperties":{"^x-":{"type":"integer"}},"additionalProperties":true}', { '{"y":""}' }, { '{"x-a":""}' } },
    { '{"propertyNames":{"maxLength":2}}', { '{"ab":1}', "1" }, { '{"abc":1}' } },
    { '{"dependentRequired":{"a":["b"]}}', { '{"c":1}', '{"a":1,"b":1}', "1" }, { '{"a":1}' } },
    { '{"dependentSchemas":{"a":{"maxProperties":1}}}', { '{"a":1}', '{"b":1,"c":1}' }, { '{"a":1,"b":1}' } },
    { '{"allOf":[{"minimum":1},{"maximum":2}]}', { "1" }, { "0", "3" } },
    { '{"anyOf":[{"type":"string"},{"minimum":5}]}', { '"a"', "6" }, { "1" } },
    { '{"oneOf":[{"multipleOf":2},{"multipleOf":3}]}', { "2", "3" }, { "6", "5" } },
    { '{"not":{"type":"string"}}', { "1" }, { '"a"' } },
    { '{"if":{"type":"string"},"then":{"minLength":2},"else":{"minimum":2}}', { '"ab"', "2" }, { '"a"', "1" } },
    { "true", { "1", "null" }, {} },
    { '{"additionalProperties":false,"properties":{"a":false}}', { "{}" }, { '{"a":1}' } },
  }

  it("applies each rule", function()
    for _, entry in ipairs(RULES) do
      for _, value in ipairs(entry[2]) do
        assert.is_nil(check(entry[1], value), entry[1] .. " " .. value)
      end
      for _, value in ipairs(entry[3]) do
        assert.is_string(check(entry[1], value), entry[1] .. " " .. value)
      end
    end
  end)

  it("says where the problem is, without the values of the client", function()
    local schema = [[{"type":"object","additionalProperties":false,"properties":{
      "items":{"items":{"required":["id"],"properties":{"quantity":{"minimum":1}}}},
      "labels":{"additionalProperties":{"type":"string"}},
      "buyer":{"anyOf":[{"type":"object","required":["name"]},{"type":"null"}]},
      "price":{"anyOf":[{"minimum":5},{"multipleOf":7}]}}}]]
    for value, expected in pairs({
      ['{"items":[{"id":1},{"id":2,"quantity":0}]}'] = ".items[1].quantity must be at least 1",
      ['{"items":[{}]}'] = ".items[0].id is required",
      ['{"labels":{"secret":1}}'] = ".labels.* must be of type string",
      ['{"buyer":{}}'] = ".buyer.name is required",
      ['{"buyer":1}'] = ".buyer does not match any of the forms of the document",
      ['{"price":1}'] = ".price does not match any of the forms of the document",
      ["[]"] = " must be of type object",
    }) do
      assert.equal(expected, (check(schema, value)))
    end
    local message, _, found = check(schema, '{"secret":1}')
    assert.same({ " has an unknown field", "secret" }, { message, found.name })
  end)

  it("follows the references of the document", function()
    local document = { components = { schemas = {
      ["a/b c"] = { type = "integer" },
      Tree = cjson.decode('{"properties":{"children":{"items":{"$ref":"#/components/schemas/Tree"}},"size":{"$ref":"#/components/schemas/a~1b%20c"}}}'),
      List = { { type = "string" } },
      Loop = { allOf = { { ["$ref"] = "#/components/schemas/Loop" } } },
    } } }
    local function reference(name, value)
      return check({ ["$ref"] = name }, value, document)
    end
    assert.is_nil(reference("#/components/schemas/Tree", '{"children":[{"size":1}]}'))
    assert.equal(".children[0].size must be of type integer", (reference("#/components/schemas/Tree", '{"children":[{"size":""}]}')))
    assert.is_string(reference("#/components/schemas/List/0", "1"))
    for name, halted in pairs({
      ["#/components/schemas/Loop"] = "too_complex",
      ["#/components/none/x"] = "unchecked",
      ["other.yaml#/x"] = "unchecked",
    }) do
      assert.equal(halted, select(2, reference(name, "1")).halted)
    end
  end)

  it("never accepts what it cannot check", function()
    for schema, value in pairs({
      ['{"unevaluatedProperties":false}'] = "{}",
      ['{"not":{"pattern":"("}}'] = '"a"',
      ['{"oneOf":[{"pattern":"("},true]}'] = '"a"',
      ['{"contains":{"pattern":"("},"minContains":0}'] = '["a"]',
      ['{"if":{"pattern":"("},"then":true}'] = '"a"',
      ['{"patternProperties":{"(":true}}'] = '{"a":1}',
      ['{"minimum":"1"}'] = "1",
    }) do
      local message, run = check(schema, value)
      assert.is_string(message, schema)
      assert.equal("unchecked", run.halted, schema)
    end
    -- Another form of the document is enough.
    assert.is_nil(check('{"anyOf":[{"pattern":"("},{"type":"string"}]}', '"a"'))
    assert.is_nil(check('{"unevaluatedProperties":true}', "{}"))
  end)

  it("gives up on an expression that takes too long", function()
    local text = '"' .. ("a"):rep(60) .. '!"'
    for _, schema in ipairs({ '{"not":{"pattern":"^(a+)+$"}}', '{"patternProperties":{"^(a+)+$":true}}' }) do
      local _, run = check(schema, schema:find("not") and text or "{" .. text .. ":1}")
      assert.equal("too_complex", run.halted)
    end
  end)

  it("gives up on a document that needs too many checks", function()
    local sleeps = 0
    helpers.request({ sleep = function() sleeps = sleeps + 1 end })
    -- Each level tries the next one twice.
    local deeper = { properties = { a = { ["$ref"] = "#/node" } } }
    local node = { anyOf = { { allOf = { deeper, false } }, { allOf = { deeper, false } } } }
    local value = "{}"
    for _ = 1, 30 do
      value = '{"a":' .. value .. "}"
    end
    local _, run = check(node, value, { node = node })
    helpers.reset()
    assert.equal("too_complex", run.halted)
    assert.is_true(sleeps > 100)
  end)

  it("reads JSON without leaving a doubt to the service", function()
    for _, text in ipairs({ "{", "", '{"a":NaN}', "0x10", '{"a":1} x', ("["):rep(129) .. ("]"):rep(129) }) do
      local value, problem = values.decode(text)
      assert.is_nil(value)
      assert.equal("is not a JSON document", problem)
    end
    assert.equal("has the same field twice", select(2, values.decode('{"a":1,"b":{"c":1,"\\u0063":2}}')))
    assert.same({ a = ':"', ['\\":'] = { b = {} } }, values.decode('{"a":":\\"","\\\\\\":":{"b":[]}}'))
    assert.is_false(values.decode("false"))
  end)
end)
