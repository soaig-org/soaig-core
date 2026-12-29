--- JSON values, as the gateway reads them.
local cjson = require "cjson.safe"

local _M = {}

-- Deeper documents are refused, as those of data-mapper.
local MAX_DEPTH = 128

local json = cjson.new()
json.decode_array_with_array_mt(true)
json.decode_max_depth(MAX_DEPTH)
json.decode_invalid_numbers(false)
json.encode_number_precision(16)

--- Type of a value, under its name in JSON.
function _M.type(value)
  if value == cjson.null then
    return "null"
  end
  if type(value) ~= "table" then
    return type(value)
  end
  return (getmetatable(value) == cjson.array_mt or value[1] ~= nil) and "array" or "object"
end

--- The same text for two equal values, whatever the order of their fields. An empty list
-- and an empty object look the same.
function _M.canonical(value)
  if type(value) ~= "table" then
    -- There is also a negative zero.
    return value == 0 and "0" or json.encode(value)
  end
  local parts = {}
  if value[1] ~= nil then
    for i, item in ipairs(value) do
      parts[i] = _M.canonical(item)
    end
    return "[" .. table.concat(parts, ",") .. "]"
  end
  for name in pairs(value) do
    parts[#parts + 1] = name
  end
  table.sort(parts)
  for i, name in ipairs(parts) do
    parts[i] = json.encode(name) .. ":" .. _M.canonical(value[name])
  end
  return "{" .. table.concat(parts, ",") .. "}"
end

local function count_fields(value)
  if type(value) ~= "table" then
    return 0
  end
  local is_list, count = getmetatable(value) == cjson.array_mt, 0
  for _, item in pairs(value) do
    count = count + (is_list and 0 or 1) + count_fields(item)
  end
  return count
end

--- Reads a JSON document. Returns nil and what is wrong. A name given twice is refused:
-- this gateway keeps the last value, and the service may read the first one.
function _M.decode(text)
  local value, err = json.decode(text)
  if err then
    return nil, "is not a JSON document"
  end
  -- Once the texts are gone, each field has left its colon.
  local _, colons = text:gsub("\\.", ""):gsub('"[^"]*"', ""):gsub(":", "")
  if colons ~= count_fields(value) then
    return nil, "has the same field twice"
  end
  return value
end

return _M
