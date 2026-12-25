--- Counts the calls that a service answered and the tokens that a model consumed, with
-- their prices, and refuses the calls once their budget is spent.
local soaig = require "soaig"
local tokens = require "plugins.pricing.tokens"

local _M = { name = "pricing", version = "0.3.0", priority = 5 }

local function refuse(reset)
  local message = "The budget of these calls is spent until the end of the month."
  local headers = { ["Retry-After"] = reset }
  if soaig.llm.call() then
    return soaig.llm.refuse(429, "budget_exceeded", message, headers)
  end
  return soaig.response.error(429, "budget_exceeded", message, headers)
end

function _M.access(conf)
  local held, reset = soaig.costs.hold(conf.price + tokens.expected_cost(conf), conf.currency)
  if not held then
    return refuse(reset)
  end
end

--- Tells whether the call counts. A failure gave nothing to the client, whether it comes
-- from the service or not, but a model that was too slow has worked.
local function counts(consumed)
  return soaig.request.was_sent() and (soaig.response.status() < 500 or consumed ~= nil)
end

function _M.log(conf)
  local consumed = tokens.consumed(conf)
  if counts(consumed) then
    soaig.costs.record(conf.price, conf.currency, consumed)
  else
    soaig.costs.release()
  end
end

return _M
