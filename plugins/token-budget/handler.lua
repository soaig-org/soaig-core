--- Gives each consumer an amount of tokens by day or by month.
-- A call holds an estimate while it runs, so that parallel calls see each other.
-- What the provider reports replaces it at the end.
local soaig = require "soaig"

local ceil = math.ceil

local _M = { name = "token-budget", version = "0.2.3", priority = 760 }

-- A counter outlives its window, for the calls that end after it.
local MARGIN_SECONDS = 3600

local WINDOWS = {}

function WINDOWS.day(now)
  return os.date("!%Y-%m-%d", now), 86400 - now % 86400
end

function WINDOWS.month(now)
  local date = os.date("!*t", now)
  -- Day 0 of the next month is the last one of this month.
  local days = os.date("*t", os.time({ year = date.year, month = date.month + 1, day = 0, hour = 12 })).day
  return os.date("!%Y-%m", now), (days - date.day + 1) * 86400 - now % 86400
end

--- Tokens under the weights of the configuration.
local function weigh(conf, usage)
  local total = 0
  for kind, weight in pairs(conf.weights) do
    total = total + usage[kind] * weight
  end
  return ceil(total)
end

--- Name of an address. An IPv6 client can change its address at will inside its /64.
local function holder_of(ip)
  local address = soaig.addresses.parse(ip)
  return address and soaig.addresses.holder(address) or ip
end

local function identity()
  local consumer = soaig.consumer.get()
  return consumer and "consumer:" .. consumer.id or "ip:" .. holder_of(soaig.request.ip())
end

--- The budgets of the client, in their current windows.
local function current_budgets(conf)
  local now, base = ngx.time(), conf._id .. ":" .. identity() .. ":"
  local all = {}
  for i, budget in ipairs(conf.budgets) do
    local period, reset = WINDOWS[budget.window](now)
    all[i] = {
      index = i, counter = base .. i .. ":" .. period, ttl = reset + MARGIN_SECONDS, budget = budget,
      reset = reset, resets_at = now + reset,
    }
  end
  return all
end

local function change(conf, held, amount)
  local value, err = soaig.counters.add(held.counter, amount, held.ttl, conf.shared)
  soaig.budgets.track(conf, held)
  if not value then
    -- Never block traffic because memory is full.
    soaig.log.error("token-budget: counter not updated: ", err)
  end
  return value
end

local function refuse(budget, reset)
  local message = "The token budget of this " .. budget.window .. " is used up. It starts again in " .. reset .. " seconds."
  return soaig.llm.refuse(429, "token_budget_exceeded", message, { ["Retry-After"] = reset })
end

--- Holds the estimate in each budget. Returns nil once the request is refused.
local function hold(conf, amount)
  local all = current_budgets(conf)
  for i, held in ipairs(all) do
    held.value = change(conf, held, amount)
    -- The last call may go past the budget: what it will consume is unknown.
    if held.value and held.value - amount >= held.budget.tokens then
      for j = 1, i do
        change(conf, all[j], -amount)
      end
      refuse(held.budget, held.reset)
      return nil
    end
  end
  return all
end

--- Answers what the client used, without calling the provider.
local function describe(conf)
  local budgets = {}
  for i, current in ipairs(current_budgets(conf)) do
    -- Adding nothing asks Redis for the total of all gateways, for the next time.
    local used = math.max(0, soaig.counters.add(current.counter, 0, current.ttl, conf.shared) or 0)
    budgets[i] = {
      window = current.budget.window,
      limit = current.budget.tokens,
      used = used,
      remaining = math.max(0, current.budget.tokens - used),
      resets_at = os.date("!%Y-%m-%dT%H:%M:%SZ", current.resets_at),
    }
  end
  return soaig.response.exit(200, { budgets = budgets }, { ["Cache-Control"] = "no-store" })
end

function _M.access(conf)
  local call = soaig.llm.call()
  if not call then
    soaig.log.error("token-budget: llm-proxy must run on the same route")
    return soaig.llm.refuse(500, "internal_error", "The gateway cannot count the tokens of this request.")
  end
  if call.asks_budget then
    return describe(conf)
  end
  if not call.operation then
    return
  end
  local state = soaig.state("token-budget")
  state.estimate = soaig.llm.estimate(conf.expected_output)
  state.amount = weigh(conf, state.estimate)
  state.held = hold(conf, state.amount)
end

--- Tells the client what is left of the budget that is the closest to its end.
function _M.header_filter()
  local tightest, least
  for _, held in ipairs(soaig.state("token-budget").held or {}) do
    local left = held.budget.tokens - (held.value or 0)
    if not least or left < least then
      tightest, least = held, left
    end
  end
  if tightest then
    soaig.response.set_header("X-Token-Budget-Limit", tightest.budget.tokens)
    soaig.response.set_header("X-Token-Budget-Remaining", math.max(0, least))
    soaig.response.set_header("X-Token-Budget-Reset", tightest.reset)
  end
end

local function warn(conf, held, before, after)
  local threshold = conf.alert_at and conf.alert_at * held.budget.tokens
  if threshold and before < threshold and after >= threshold then
    local consumer = soaig.consumer.get()
    soaig.log.warn("token-budget: ", consumer and consumer.name or soaig.request.ip(), " has used ", after, " of ",
      held.budget.tokens, " tokens for this ", held.budget.window)
  end
end

function _M.log(conf)
  local state = soaig.state("token-budget")
  if not state.held then
    return
  end
  local usage = soaig.llm.consumed(state.estimate)
  local spent = usage and weigh(conf, usage) or 0
  for _, held in ipairs(state.held) do
    local after = held.value and change(conf, held, spent - state.amount)
    if after then
      warn(conf, held, after - spent, after)
    end
  end
end

return _M
