--- Finds the country of a client from its address, and allows or denies it.
local soaig = require "soaig"

local _M = { name = "geoip", version = "0.2.0", priority = 1890 }

-- Reserved by ISO 3166 for private use: it never becomes the code of a country.
local UNKNOWN = "XX"

local function set(list)
  if not list then
    return nil
  end
  local members = {}
  for _, country in ipairs(list) do
    members[country] = true
  end
  return members
end

function _M.prepare(config)
  local never, err = soaig.addresses.ranges(config.never or {})
  if not never then
    return nil, err
  end
  return { allow = set(config.allow), deny = set(config.deny), never = never, header_name = config.header_name }
end

local function is_allowed(conf, country)
  if conf.deny and conf.deny[country] then
    return false
  end
  return not conf.allow or conf.allow[country] == true
end

--- Tells whether this client passes from any country.
local function is_exempt(conf)
  local address = soaig.addresses.parse(soaig.request.ip())
  return address ~= nil and soaig.addresses.within(conf.never, address)
end

function _M.access(conf)
  local country = soaig.request.country() or UNKNOWN
  soaig.request.annotate("country", country)
  soaig.traffic.count_country(country)
  if conf.header_name then
    soaig.request.set_header(conf.header_name, country)
  end
  if not is_allowed(conf, country) and not is_exempt(conf) then
    return soaig.response.error(403, "forbidden", "This route is not available in your country.")
  end
end

return _M
