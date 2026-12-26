--- What the provider says of a person or of an application.
local _M = {}

--- Value of a claim. A dot leads into an object, for a name that no claim has: Keycloak
-- puts its roles in `realm_access.roles`.
function _M.value(claims, name)
  local value = claims[name]
  if value ~= nil then
    return value
  end
  value = claims
  for part in name:gmatch("[^.]+") do
    if type(value) ~= "table" then
      return nil
    end
    value = value[part]
  end
  return value
end

--- The value of a claim as a text, or nil for a list, an object or null.
function _M.text(claims, name)
  local value = _M.value(claims, name)
  local kind = type(value)
  if kind == "string" or kind == "number" or kind == "boolean" then
    return tostring(value)
  end
end

local function list_of(value)
  return type(value) == "table" and value or { value }
end

local function holds(claims, name, accepted)
  for _, value in ipairs(list_of(_M.value(claims, name))) do
    if accepted[tostring(value)] then
      return true
    end
  end
  return false
end

--- Prepares the option required_claims for the function below.
function _M.requirement(config)
  local required = {}
  for name, values in pairs(config) do
    local accepted = {}
    for _, value in ipairs(values) do
      accepted[value] = true
    end
    required[name] = accepted
  end
  return required
end

--- Tells whether each required claim holds one of its accepted values.
function _M.satisfy(claims, required)
  for name, accepted in pairs(required) do
    if not holds(claims, name, accepted) then
      return false
    end
  end
  return true
end

--- The value of a claim for a header, with a comma between the items of a list. An item
-- must not look like two of them, and a header is a single line.
local function header_value(value)
  local items = {}
  for _, item in ipairs(list_of(value)) do
    if type(item) ~= "table" and type(item) ~= "userdata" then
      items[#items + 1] = tostring(item):gsub("%c", " ")
    end
  end
  if type(value) == "table" then
    for i, item in ipairs(items) do
      items[i] = item:gsub(",", "%%2C")
    end
  end
  return #items > 0 and table.concat(items, ",") or nil
end

--- Values of the headers that show the claims to the service.
function _M.headers(claims, claim_headers)
  local headers = {}
  for header, name in pairs(claim_headers) do
    headers[header] = header_value(_M.value(claims, name))
  end
  return headers
end

return _M
