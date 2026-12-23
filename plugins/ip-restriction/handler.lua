--- Allows or denies a client according to its address.
local soaig = require "soaig"

local _M = { name = "ip-restriction", version = "0.2.0", priority = 1900 }

function _M.prepare(config)
  local prepared = {}
  for _, list in ipairs({ "allow", "deny" }) do
    if config[list] then
      local err
      prepared[list], err = soaig.addresses.ranges(config[list])
      if err then
        return nil, err
      end
    end
  end
  return prepared
end

function _M.access(conf)
  local address = soaig.addresses.parse(soaig.request.ip())
  local allowed = address ~= nil
  if allowed and conf.deny then
    allowed = not soaig.addresses.within(conf.deny, address)
  end
  if allowed and conf.allow then
    allowed = soaig.addresses.within(conf.allow, address)
  end
  if not allowed then
    return soaig.response.error(403, "forbidden", "This address cannot use this route.")
  end
end

return _M
