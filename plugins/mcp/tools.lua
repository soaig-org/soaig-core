--- Turns the call of a tool into the REST request that it stands for.
local cjson = require "cjson.safe"
local views = require "plugins.mcp.views"

local _M = {}

local json = cjson.new()
json.decode_array_with_array_mt(true)
-- Enough for every integer that JavaScript represents exactly.
json.encode_number_precision(16)

--- Reads and writes JSON without turning an empty list into an object.
_M.json = json

function _M.is_object(value)
  return type(value) == "table" and getmetatable(value) ~= cjson.array_mt
end

--- Encodes a value with its keys in order. Lua has none: without this, each
-- worker would describe the same tool differently, and the prompt that holds it
-- would miss the cache of the model provider.
local function encode_sorted(value)
  if type(value) ~= "table" then
    return json.encode(value)
  end
  local parts = {}
  if not _M.is_object(value) then
    for i, item in ipairs(value) do
      parts[i] = encode_sorted(item)
    end
    return "[" .. table.concat(parts, ",") .. "]"
  end
  for name in pairs(value) do
    parts[#parts + 1] = name
  end
  table.sort(parts)
  for i, name in ipairs(parts) do
    parts[i] = json.encode(name) .. ":" .. encode_sorted(value[name])
  end
  return "{" .. table.concat(parts, ",") .. "}"
end

--- Definition of a tool, in JSON, as clients read it.
local function definition(tool)
  return encode_sorted({
    name = tool.name,
    description = tool.description,
    inputSchema = tool.input_schema,
    annotations = {
      readOnlyHint = tool.method == "GET",
      idempotentHint = tool.method ~= "POST" and tool.method ~= "PATCH",
    },
    _meta = tool.view and { ui = { resourceUri = views.URI } },
  })
end

--- Prepares a tool of the configuration.
function _M.prepare(tool, base_path)
  local path = base_path:gsub("/$", "") .. tool.path
  local known = {}
  for argument in path:gmatch("{(.-)}") do
    known[argument] = true
  end
  for _, map in ipairs({ tool.query, tool.headers }) do
    for argument in pairs(map) do
      known[argument] = true
    end
  end
  if tool.body then
    known[tool.body] = true
  end
  return {
    name = tool.name,
    method = tool.method,
    path = path,
    -- A path that the router can read, to tell which tools a route serves.
    sample_path = path:gsub("{.-}", "0"),
    query = tool.query,
    headers = tool.headers,
    body = tool.body,
    known = known,
    required = tool.input_schema.required or {},
    definition = definition(tool),
  }
end

local function text_of(value)
  local kind = type(value)
  if kind == "string" then
    return value
  end
  if kind == "number" or kind == "boolean" then
    return json.encode(value)
  end
end

--- Text of an argument in a path. Services that decode "%2F" would read "../" in
-- it as a way to another operation.
local function path_segment(value)
  local text = text_of(value)
  if not text or text == "" then
    return nil
  end
  for segment in text:gmatch("[^/\\]+") do
    if segment == "." or segment == ".." then
      return nil
    end
  end
  return ngx.escape_uri(text, 2)
end

--- A list repeats the parameter.
local function query_value(value)
  if type(value) ~= "table" then
    return text_of(value)
  end
  if _M.is_object(value) then
    return nil
  end
  local values = {}
  for i, item in ipairs(value) do
    values[i] = text_of(item)
    if not values[i] then
      return nil
    end
  end
  return values
end

local function header_value(value)
  local text = text_of(value)
  return text and not text:find("%c") and text or nil
end

--- Drops the arguments that are null, which stands for absent, and names the
-- first one that is unknown or missing.
local function clean_arguments(tool, arguments)
  local clean = {}
  for name, value in pairs(arguments) do
    if not tool.known[name] then
      return nil, "Unknown argument: " .. tostring(name)
    end
    if value ~= cjson.null or name == tool.body then
      clean[name] = value
    end
  end
  for _, name in ipairs(tool.required) do
    if clean[name] == nil then
      return nil, "Missing argument: " .. name
    end
  end
  return clean
end

--- Applies `convert` to the arguments of a map of names.
local function convert_all(names, arguments, convert)
  local converted = {}
  for argument, name in pairs(names) do
    if arguments[argument] ~= nil then
      converted[name] = convert(arguments[argument])
      if converted[name] == nil then
        return nil, "Invalid argument: " .. argument
      end
    end
  end
  return converted
end

--- REST request that a call stands for, or nil and what the model did wrong.
function _M.request(tool, arguments)
  local clean, err = clean_arguments(tool, arguments)
  if not clean then
    return nil, err
  end
  local invalid
  local path = tool.path:gsub("{(.-)}", function(name)
    local segment = path_segment(clean[name])
    invalid = invalid or not segment and name
    return segment or ""
  end)
  if invalid then
    return nil, "Invalid argument: " .. invalid
  end
  local query, headers
  query, err = convert_all(tool.query, clean, query_value)
  if err then
    return nil, err
  end
  headers, err = convert_all(tool.headers, clean, header_value)
  if err then
    return nil, err
  end
  local body
  if tool.body and clean[tool.body] ~= nil then
    body = json.encode(clean[tool.body])
    if not body then
      -- NaN and infinity, which the parser accepts, cannot be written.
      return nil, "Invalid argument: " .. tool.body
    end
  end
  return {
    method = tool.method, path = path, query = query, headers = headers, body = body,
  }
end

return _M
