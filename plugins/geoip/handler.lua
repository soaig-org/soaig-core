--- Finds the country of a client from its address, and allows or denies it.
local countries = require "plugins.geoip.countries"
local soaig = require "soaig"
local traffic = require "plugins.geoip.traffic"

local _M = { name = "geoip", version = "0.3.0", priority = 1890 }

-- Reserved by ISO 3166 for private use: it never becomes the code of a country.
local UNKNOWN = "XX"
local SCAN_SECONDS = 60

-- Where the package of the plugin is, and when its database was last looked at.
local folder, scanned_at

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

--- Reads the database before the first request: in the master process for the plugin of
-- the image, whose workers then share its memory.
function _M.init(plugin_folder)
  folder, scanned_at = plugin_folder, ngx.time()
  countries.open(os.getenv("SOAIG_GEOIP_DATABASE"), folder)
end

--- Shares the counts of this worker, and follows the changes of the database.
function _M.every_second()
  traffic.flush()
  local now = ngx.time()
  if now - scanned_at >= SCAN_SECONDS then
    scanned_at = now
    countries.refresh(os.getenv("SOAIG_GEOIP_DATABASE"), folder)
  end
end

--- The requests of the last hour by country, for the control plane.
function _M.report()
  return { countries = traffic.report() }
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
  local country = countries.of(ngx.var.binary_remote_addr) or UNKNOWN
  -- The other plugins read it there, see soaig.request.country.
  soaig.request.annotate("country", country)
  traffic.count(soaig.route.get().workspace, country)
  if conf.header_name then
    soaig.request.set_header(conf.header_name, country)
  end
  if not is_allowed(conf, country) and not is_exempt(conf) then
    return soaig.response.error(403, "forbidden", "This route is not available in your country.")
  end
end

return _M
