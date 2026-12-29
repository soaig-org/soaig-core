--- Reads the parameters of a request as their OpenAPI document describes them: the path,
-- the query, the headers and the cookies only hold texts.
local pointer = require "plugins.request-validator.pointer"
local schemas = require "plugins.request-validator.schema"
local values = require "plugins.request-validator.values"
local cjson = require "cjson.safe"

local _M = {}

-- Forms inside forms, read to know the type of a parameter.
local MAX_DEPTH = 10

-- Style of a list in one text, and what separates its items.
local SEPARATORS = { form = ",", simple = ",", spaceDelimited = " ", pipeDelimited = "|" }

local function object(value)
  return type(value) == "table" and value or {}
end

local function add_types(schema, types)
  for _, name in ipairs(type(schema.type) == "table" and schema.type or { schema.type }) do
    types[name] = true
  end
  if schema.type == nil then
    for _, value in ipairs(object(schema.enum)) do
      types[values.type(value)] = true
    end
    if schema.const ~= nil then
      types[values.type(schema.const)] = true
    end
  end
end

--- Collects what a schema says of its types and of its fields, in all its forms.
local function describe(document, source, found, depth)
  local schema = pointer.resolve(document, source)
  local others = schema.additionalProperties
  add_types(schema, found.types)
  for name, property in pairs(object(schema.properties)) do
    found.types.object, found.properties[name] = true, property
  end
  found.is_open = found.is_open or others == true or type(others) == "table"
  found.items = found.items or schema.items
  for _, keyword in ipairs(depth < MAX_DEPTH and { "allOf", "anyOf", "oneOf" } or {}) do
    for _, form in ipairs(object(schema[keyword])) do
      describe(document, form, found, depth + 1)
    end
  end
  return found
end

local function description(document, source)
  return describe(document, source, { types = {}, properties = {} }, 1)
end

--- Gives a text the type that its schema expects, when it looks like one.
local function converter(document, source)
  local types = description(document, source).types
  return function(text)
    if (types.integer or types.number) and text:find("^%-?%d[%d.eE+-]*$") and tonumber(text) then
      return tonumber(text)
    end
    if types.boolean and (text == "true" or text == "false") then
      return text == "true"
    end
    return text
  end
end

local function split(text, separator)
  local parts, start = {}, 1
  while true do
    local stop = text:find(separator, start, true)
    parts[#parts + 1] = text:sub(start, (stop or 0) - 1)
    if not stop then
      return parts
    end
    start = stop + 1
  end
end

local function list_of(texts, convert)
  local list = setmetatable({}, cjson.array_mt)
  for i, text in ipairs(texts) do
    list[i] = convert(text)
  end
  return list
end

-- objects -------------------------------------------------------------------

--- Returns a function that gives its type to a field.
local function field_converter(document, properties)
  local converters = {}
  for name, schema in pairs(properties) do
    converters[name] = converter(document, schema)
  end
  return function(name, text)
    local convert = converters[name]
    if convert then
      return convert(text)
    end
    return text
  end
end

--- "role,admin,age,42", or "role=admin,age=42" when the fields are exploded.
local function object_in_text(text, separator, exploded, convert)
  local parts, result = split(text, separator), {}
  for i = 1, #parts, exploded and 1 or 2 do
    local name, value = parts[i], parts[i + 1]
    if exploded then
      name, value = parts[i]:match("^([^=]*)=(.*)$")
    end
    if not value then
      return text
    end
    result[name] = convert(name, value)
  end
  return result
end

--- Collects the fields that are query parameters of their own.
local function object_in_query(queries, name_of, convert)
  local result
  for parameter, value in pairs(queries) do
    local name = name_of(parameter)
    if name then
      result = result or {}
      if type(value) == "string" then
        value = convert(name, value)
      end
      result[name] = value
    end
  end
  return result
end

-- parameters ----------------------------------------------------------------

--- One text, or a list of them when the client repeats the parameter: a service may read
-- the first or the last one, so the list only suits a schema that expects one.
local function read_text(convert)
  return function(value)
    if type(value) == "table" then
      return list_of(value, convert)
    end
    return convert(value)
  end
end

local function read_list(separator, convert)
  return function(value)
    if type(value) == "table" then
      return list_of(value, convert)
    end
    return list_of(separator and split(value, separator) or { value }, convert)
  end
end

--- Reads a parameter that holds a JSON document. A text that is not one stays a text.
local function read_json(value)
  local document
  if type(value) == "string" then
    document = values.decode(value)
  end
  if document == nil then
    return value
  end
  return document
end

--- How to read the value of a parameter, once found under its name. Nil when the plugin does
-- not know its style.
local function reader(parameter, shape, document, schema)
  if parameter.content then
    return read_json
  end
  if parameter.is_exploded == false or parameter.place ~= "query" then
    parameter.separator = SEPARATORS[parameter.style]
    if not parameter.separator then
      return nil
    end
  end
  if shape.types.array then
    return read_list(parameter.separator, converter(document, shape.items))
  end
  if shape.types.object then
    local convert = field_converter(document, shape.properties)
    return function(value)
      if type(value) == "table" then
        return list_of(value, tostring)
      end
      return object_in_text(value, parameter.separator, parameter.is_exploded, convert)
    end
  end
  return read_text(converter(document, schema))
end

--- For an object whose fields are query parameters of their own: a function that returns
-- the field that a query parameter stands for, or nil.
local function field_names(parameter, shape)
  if parameter.content or parameter.place ~= "query" or not shape.types.object then
    return nil
  end
  if parameter.style == "deepObject" then
    local prefix = parameter.name .. "["
    return function(name)
      return name:sub(1, #prefix) == prefix and name:sub(-1) == "]" and name:sub(#prefix + 1, -2) or nil
    end
  end
  if parameter.style == "form" and parameter.is_exploded then
    return function(name)
      return shape.properties[name] ~= nil and name or nil
    end
  end
end

local function schema_of(source)
  local _, content = next(object(source.content))
  return content and object(content).schema or source.schema
end

--- Prepares a parameter of the document.
function _M.prepare(document, source)
  local style = source.style or (source["in"] == "query" or source["in"] == "cookie") and "form" or "simple"
  local is_exploded = source.explode
  if is_exploded == nil then
    is_exploded = style == "form"
  end
  local parameter = {
    name = source.name, place = source["in"], is_required = source.required == true, content = source.content ~= nil,
    allows_empty = source.allowEmptyValue == true, style = style, is_exploded = is_exploded,
  }
  local schema = schema_of(source)
  local shape = description(document, schema)
  parameter.check = schemas.compile(document, schema)
  parameter.field_of = field_names(parameter, shape)
  -- An open object takes any query parameter.
  parameter.is_open = parameter.field_of ~= nil and style == "form" and shape.is_open
  if parameter.field_of then
    parameter.convert = field_converter(document, shape.properties)
    return parameter
  end
  parameter.read = reader(parameter, shape, document, schema)
  if not parameter.read then
    parameter.read = function(value) return value end
    parameter.check = schemas.unreadable("the style " .. style .. " is not supported")
  end
  return parameter
end

--- Value of a parameter, or nil when the request does not have it. `parts` holds the texts
-- of the request by place, then by name.
local function value_of(parameter, parts)
  local texts = parts[parameter.place]
  if parameter.field_of then
    return object_in_query(texts, parameter.field_of, parameter.convert)
  end
  local name = parameter.place == "header" and parameter.name:lower() or parameter.name
  local text = texts[name]
  if text == nil or text == "" and parameter.allows_empty then
    return nil, text ~= nil
  end
  return parameter.read(text)
end

--- Checks a parameter. Returns a problem, or nil.
function _M.check(parameter, parts, run)
  local value, is_empty = value_of(parameter, parts)
  local found
  if value ~= nil then
    found = parameter.check(value, run)
  elseif parameter.is_required and not is_empty then
    found = { place = "", message = "is required" }
  end
  if found then
    found.place = parameter.place .. "." .. parameter.name .. found.place
  end
  return found
end

--- Name of a query parameter that none of these describe, or nil.
function _M.unknown_query(parameters, known, queries)
  for name in pairs(queries) do
    local is_known = known[name]
    for _, parameter in ipairs(parameters) do
      is_known = is_known or parameter.is_open or parameter.place == "query"
        and (parameter.field_of and parameter.field_of(name) or parameter.name == name)
    end
    if not is_known then
      return name
    end
  end
end

return _M
