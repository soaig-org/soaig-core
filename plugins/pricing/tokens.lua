--- Prices of the tokens of a model.
local soaig = require "soaig"

local _M = {}

local TOKENS_IN_A_PRICE = 1e6
-- Output held for a call while it runs. The real number replaces it at the end.
local EXPECTED_OUTPUT = 1000

local KINDS = { "input", "cached_input", "cache_write", "output" }

local FREE = { input = 0, output = 0 }

-- Models without a price that the logs already named.
local told = {}

--- Call to a model whose tokens have a price, or nil.
local function priced_call(conf)
  local call = conf.token_prices and soaig.llm.call()
  return call and call.operation and call or nil
end

--- First price of the provider that has the request now, for the model that it was asked.
local function price_of(conf, call)
  local provider = soaig.service.get().name
  for _, price in ipairs(conf.token_prices) do
    if (not price.provider or price.provider == provider) and (not price.model or price.model == call.model) then
      return price, provider
    end
  end
  return nil, provider
end

local function price_of_kind(price, kind)
  return price[kind] or price.input
end

--- What the tokens of the request may cost.
function _M.expected_cost(conf)
  local call = priced_call(conf)
  local price = call and price_of(conf, call)
  if not price then
    return 0
  end
  local estimate, cost = soaig.llm.estimate(EXPECTED_OUTPUT), 0
  soaig.state("pricing").estimate = estimate
  for _, kind in ipairs(KINDS) do
    cost = cost + estimate[kind] * price_of_kind(price, kind) / TOKENS_IN_A_PRICE
  end
  return cost
end

--- Only names a model that the provider knows: a client may ask for anything.
local function tell_missing(call, provider)
  local name = provider .. "/" .. call.model
  if call.usage and not told[name] then
    told[name] = true
    soaig.log.warn("pricing: the tokens of ", name, " have no price, they are counted for nothing")
  end
end

--- Tokens that the call consumed, with their prices, for soaig.costs.record. Nil when it
-- consumed none.
function _M.consumed(conf)
  local call = priced_call(conf)
  local usage = call and soaig.llm.consumed(soaig.state("pricing").estimate or soaig.llm.estimate(EXPECTED_OUTPUT))
  if not usage then
    return nil
  end
  local price, provider = price_of(conf, call)
  if not price then
    tell_missing(call, provider)
    price = FREE
  end
  local list = {}
  for _, kind in ipairs(KINDS) do
    if usage[kind] > 0 then
      list[#list + 1] = {
        -- The names of the configuration are the only ones: a client could invent others.
        provider = provider, model = price.model or "", kind = kind, price = price_of_kind(price, kind), count = usage[kind],
      }
    end
  end
  return list
end

return _M
