--- Finds the country of a client from its address, and allows or denies it.
local soaig = require "soaig"

local _M = { name = "geoip", version = "0.1.0", priority = 1890 }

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
  return { allow = set(config.allow), deny = set(config.deny), header_name = config.header_name }
end

local function is_allowed(conf, country)
  if conf.deny and conf.deny[country] then
    return false
  end
  return not conf.allow or conf.allow[country] == true
end

function _M.access(conf)
  local country = soaig.request.country() or UNKNOWN
  soaig.request.annotate("country", country)
  soaig.traffic.count_country(country)
  if conf.header_name then
    soaig.request.set_header(conf.header_name, country)
  end
  if not is_allowed(conf, country) then
    return soaig.response.error(403, "forbidden", "This route is not available in your country.")
  end
end

return _M
