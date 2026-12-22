--- Largest request body that each service accepts.
local soaig = require "soaig"

local _M = {}

local UNITS = { [""] = 1, k = 2 ^ 10, m = 2 ^ 20, g = 2 ^ 30 }

local default

--- Bytes in a size written like the ones of nginx: "512k", "10m".
local function bytes(name, value)
  local number, unit = value:lower():match("^([1-9]%d*)([kmg]?)$")
  if not number then
    error(name .. ' must be a size such as "10m", not "' .. value .. '"', 0)
  end
  return tonumber(number) * UNITS[unit]
end

--- Reads the limit of the services that have none of their own. nginx refuses
-- anything above the ceiling by itself.
function _M.init(max_body_size, ceiling)
  default = bytes("SOAIG_MAX_BODY_SIZE", max_body_size)
  if default > bytes("SOAIG_BODY_SIZE_CEILING", ceiling) then
    error("SOAIG_MAX_BODY_SIZE cannot be above SOAIG_BODY_SIZE_CEILING, which is " .. ceiling, 0)
  end
end

--- Bytes that the service accepts.
function _M.limit(service)
  return service.max_body_size or default
end

--- Tells whether the service accepts the body of the current request.
function _M.accepted(service)
  local size = soaig.request.body_size()
  return size ~= nil and size <= _M.limit(service)
end

return _M
