--- Gives each consumer an amount of tokens by day or by month.
-- A call holds an estimate while it runs, so that parallel calls see each other.
-- What the provider reports replaces it at the end.
local soaig = require "soaig"

local ceil = math.ceil

local _M = { name = "token-budget", version = "0.2.1", priority = 760 }

local BYTES_PER_TOKEN = 4
-- Long texts without any space are images or files in base64. Providers count
-- them by size of the image, which is not known here.
local MEDIA_BYTES = 2000
local MEDIA_TOKENS = 1500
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

--- Tokens in a value of the request: a rough estimate, made without the tokenizer
-- of the model.
local function estimate(value)
  if type(value) == "table" then
    local total = 0
    for _, item in pairs(value) do
      total = total + estimate(item)
    end
    return total
  end
  if type(value) ~= "string" then
    return 0
  end
  if #value > MEDIA_BYTES and not value:find("[ \n]") then
    return MEDIA_TOKENS
  end
  return #value / BYTES_PER_TOKEN
end

local LIMITS = { "max_completion_tokens", "max_output_tokens", "max_tokens" }

--- Output to hold. A provider may read only one of the limits: the largest counts.
local function expected_output(conf, call)
  if call.operation == "embeddings" then
    return 0
  end
  local largest
  for _, name in ipairs(LIMITS) do
    local limit = call.request[name]
    -- JSON can hold a negative number, and the parser accepts NaN: neither may give
    -- tokens back.
    if type(limit) == "number" and limit >= 0 then
      largest = math.max(largest or 0, limit)
    end
  end
  return math.min(conf.expected_output, largest or math.huge)
end

local function identity()
  local consumer = soaig.consumer.get()
  return consumer and "consumer:" .. consumer.id or "ip:" .. soaig.request.ip()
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
  local state, weights = soaig.state("token-budget"), conf.weights
  state.input, state.output = ceil(estimate(call.request)), expected_output(conf, call)
  state.amount = ceil(state.input * weights.input + state.output * weights.output)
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

-- The client left, or the gateway stopped waiting: the provider went on.
local ABANDONED = { [499] = true, [504] = true }

--- What the call really cost.
local function cost(conf, call, state)
  local status = soaig.response.status()
  if status >= 400 and not ABANDONED[status] then
    return 0
  end
  local usage, weights = call.usage, conf.weights
  if not usage then
    usage = { input = state.input, cached_input = 0, cache_write = 0, output = state.output }
  end
  local output = usage.output
  if not (call.usage and call.complete) then
    -- The stream was cut, or did not tell. Each event held one token or more.
    output = math.max(output, state.output, call.events or 0)
  end
  return ceil(math.max(0, usage.input - usage.cached_input - usage.cache_write) * weights.input
    + usage.cached_input * weights.cached_input + usage.cache_write * weights.cache_write + output * weights.output)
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
  local spent = cost(conf, soaig.llm.call(), state)
  for _, held in ipairs(state.held) do
    local after = held.value and change(conf, held, spent - state.amount)
    if after then
      warn(conf, held, after - spent, after)
    end
  end
end

return _M
