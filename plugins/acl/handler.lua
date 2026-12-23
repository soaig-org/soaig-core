--- Allows or denies a consumer according to its groups.
local soaig = require "soaig"

local _M = { name = "acl", version = "0.2.0", priority = 950 }

local function in_any(groups)
  for _, group in ipairs(groups) do
    if soaig.consumer.in_group(group) then
      return true
    end
  end
  return false
end

function _M.access(conf)
  local allowed = soaig.consumer.get() ~= nil
  if allowed and conf.deny then
    allowed = not in_any(conf.deny)
  end
  if allowed and conf.allow then
    allowed = in_any(conf.allow)
  end
  if not allowed then
    return soaig.response.error(403, "forbidden", "This consumer cannot use this route.")
  end
end

return _M
