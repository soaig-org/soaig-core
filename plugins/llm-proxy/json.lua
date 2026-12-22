--- Changes a few fields of a JSON document and leaves the rest byte for byte.
-- Writing the whole document again would turn [] into {}, reorder the fields and
-- lose the prompt cache of the provider.
local cjson = require "cjson.safe"

local byte = string.byte
local sub = string.sub

local _M = {}

local QUOTE, BACKSLASH = byte('"\\', 1, 2)
local ENDS = { [byte(",")] = true, [byte("}")] = true }
local DEPTH = { [byte("{")] = 1, [byte("[")] = 1, [byte("}")] = -1, [byte("]")] = -1 }

--- Position of the quote that ends the string which starts at `position`.
local function string_end(text, position)
  position = position + 1
  local char = byte(text, position)
  while char and char ~= QUOTE do
    position = position + (char == BACKSLASH and 2 or 1)
    char = byte(text, position)
  end
  return position
end

--- Position of the comma or of the brace that follows the value.
local function value_end(text, position)
  local depth = 0
  local char = byte(text, position)
  while char and not (depth == 0 and ENDS[char]) do
    if char == QUOTE then
      position = string_end(text, position)
    else
      depth = depth + (DEPTH[char] or 0)
    end
    position = position + 1
    char = byte(text, position)
  end
  return position
end

--- First and last bytes of the value of each field of the outer object. `text` is
-- a valid document. Returns nil when it is not an object, or when a field is there
-- twice: two readers could choose different ones.
function _M.fields(text)
  local fields = {}
  local position = text:find('["}]')
  while byte(text, position) == QUOTE do
    local stop = string_end(text, position)
    local name = cjson.decode(sub(text, position, stop))
    if fields[name] then
      return nil
    end
    local colon = text:find(":", stop, true)
    if not colon then
      return nil
    end
    local start = colon + 1
    local finish = value_end(text, start)
    fields[name] = { start, finish - 1 }
    position = text:find('["}]', finish)
  end
  return fields
end

--- Gives new values, written in JSON, to fields of the outer object, which holds
-- at least one. `fields` comes from the function above.
function _M.change(text, fields, values)
  local places, added = {}, ""
  for name, value in pairs(values) do
    local place = fields[name]
    if place then
      places[#places + 1] = { place[1], place[2], value }
    else
      added = added .. cjson.encode(name) .. ":" .. value .. ","
    end
  end
  -- From the end, so that the other positions stay right.
  table.sort(places, function(a, b) return a[1] > b[1] end)
  for _, place in ipairs(places) do
    text = sub(text, 1, place[1] - 1) .. place[3] .. sub(text, place[2] + 1)
  end
  local opening = text:find("{", 1, true)
  return sub(text, 1, opening) .. added .. sub(text, opening + 1)
end

return _M
