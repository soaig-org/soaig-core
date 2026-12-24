--- Counts the calls that a service answered, with their price, and refuses them once
-- their budget is spent.
local soaig = require "soaig"

local _M = { name = "pricing", version = "0.2.0", priority = 5 }

function _M.access(conf)
  local held, reset = soaig.costs.hold(conf.price, conf.currency)
  if not held then
    return soaig.response.error(429, "budget_exceeded", "The budget of this API is spent until the end of the month.",
      { ["Retry-After"] = reset })
  end
end

function _M.log(conf)
  -- A failure gave nothing to the client, whether it comes from the service or not.
  if soaig.request.was_sent() and soaig.response.status() < 500 then
    soaig.costs.record(conf.price, conf.currency)
  else
    soaig.costs.release()
  end
end

return _M
