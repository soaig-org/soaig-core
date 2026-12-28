--- Follows the references of an OpenAPI document, which stay inside it.
local _M = {}

-- Stops the references that go around in circles.
local MAX_REFERENCES = 20

--- Target of a reference such as "#/components/schemas/Order", or nil.
function _M.find(document, reference)
  if reference == "#" then
    return document
  end
  local path = reference:match("^#(/.*)$")
  if not path then
    return nil
  end
  local current = document
  for part in path:gmatch("/([^/]*)") do
    if type(current) ~= "table" then
      return nil
    end
    local name = part:gsub("%%(%x%x)", function(hex) return string.char(tonumber(hex, 16)) end):gsub("~1", "/"):gsub("~0", "~")
    local value = current[name]
    if value == nil and name:find("^%d+$") then
      value = current[tonumber(name) + 1]
    end
    current = value
  end
  return current
end

--- The object itself, or the one that its references lead to. An empty one stands for
-- what is not an object, with the reference that leads nowhere, if there is one.
function _M.resolve(document, object)
  local reference
  for _ = 1, MAX_REFERENCES do
    if type(object) ~= "table" then
      return {}, reference
    end
    if type(object["$ref"]) ~= "string" then
      return object
    end
    reference = object["$ref"]
    object = _M.find(document, reference)
  end
  return {}, reference
end

return _M
