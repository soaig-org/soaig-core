--- Counts the calls that a service answered, with their price.
local soaig = require "soaig"

local _M = { name = "pricing", version = "0.1.1", priority = 5 }

function _M.log(conf)
  -- A failure gave nothing to the client, whether it comes from the service or not.
  if soaig.request.was_sent() and soaig.response.status() < 500 then
    soaig.costs.record(conf.price, conf.currency)
  end
end

return _M
