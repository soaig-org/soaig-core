--- Sends the clients to the same path at another scheme, host or port.
local soaig = require "soaig"

-- After the refusals of an address, and before the authentication: it shows nothing of the
-- service, and a key has no reason to travel in clear.
local _M = { name = "redirect", version = "0.1.0", priority = 1850 }

local USUAL_PORTS = { http = 80, https = 443 }

--- Address asked for by the client, and the one where the plugin sends it.
local function addresses(conf)
  local from = { scheme = soaig.request.scheme(), host = soaig.request.host(), port = soaig.request.port() }
  local scheme = conf.scheme or from.scheme
  local usual_port = scheme ~= from.scheme and USUAL_PORTS[scheme] or from.port
  return from, { scheme = scheme, host = conf.host or from.host, port = conf.port or usual_port }
end

function _M.access(conf)
  local from, to = addresses(conf)
  if to.scheme == from.scheme and to.host == from.host and to.port == from.port then
    return -- it is there already: a redirect would never end
  end
  local authority = to.port == USUAL_PORTS[to.scheme] and to.host or to.host .. ":" .. to.port
  return soaig.response.exit(conf.status, nil, { Location = to.scheme .. "://" .. authority .. soaig.request.uri() })
end

return _M
