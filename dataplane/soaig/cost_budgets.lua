--- Budgets that stop the calls once they are spent. The control plane knows what every
-- gateway spent, as of the last report. This gateway adds what it accepted since, at
-- once: its own workers never go past a budget by more than one call.
local cjson = require "cjson.safe"
local ledger = require "soaig.ledger"

local _M = {}

-- Four totals for each budget and each month:
--   held      calls that this gateway accepted, even the ones that are not over
--   counted   the ones that the costs hold too, so that the next report tells them
--   reported  what `counted` was at the last report
--   before    spent by every gateway as of the last answer, without what `held` has
local HELD, COUNTED, REPORTED, BEFORE = "held:", "counted:", "reported:", "before:"

-- Adding decimal prices again and again leaves a tiny error.
local PRECISION = 1e-9

local settled = {}

local function name_of(budget, now)
  return budget.id .. ":" .. os.date("!%Y-%m", now)
end

--- Seconds before the budgets start again.
local function remaining(now)
  local date = os.date("!*t", now)
  -- Day 0 of the next month is the last one of this month.
  local days = os.date("*t", os.time({ year = date.year, month = date.month + 1, day = 0, hour = 12 })).day
  return (days - date.day + 1) * 86400 - now % 86400
end

--- The budgets that a route may spend. Returns nil when there is none.
function _M.of_route(budgets, route)
  local found
  for _, budget in ipairs(budgets or {}) do
    if budget.workspace == route.workspace and (not budget.service or budget.service == route.service.id)
      and (not budget.route or budget.route == route.id) then
      found = found or {}
      found[#found + 1] = budget
    end
  end
  return found
end

local function change(names, amount)
  for _, name in ipairs(names) do
    ledger.add(HELD .. name, amount)
  end
end

local function covers(budget, consumer)
  return not budget.consumer or consumer ~= nil and consumer.id == budget.consumer
end

--- Adds an amount to what this gateway holds. Returns false when the budget was already
-- spent.
local function take(budget, name, amount)
  local held, err = ledger.add(HELD .. name, amount)
  if not held then
    -- Never block traffic because memory is full.
    ngx.log(ngx.ERR, "a budget is not followed: ", err)
    return true
  end
  local before = ngx.shared.soaig_costs:get(BEFORE .. name) or 0
  return held - amount + before < budget.budget * (1 - PRECISION)
end

--- Holds the price of a call in each budget that covers it. Returns nil and the seconds
-- before the next month when one of them is spent.
function _M.hold(ctx, price, currency)
  local now, names = ngx.time(), {}
  for _, budget in ipairs(ctx.route.cost_budgets or {}) do
    if covers(budget, ctx.consumer) then
      local name = name_of(budget, now)
      local amount = budget.currency == currency and price or 0
      if amount > 0 then
        names[#names + 1] = name
      end
      if not take(budget, name, amount) then
        change(names, -price)
        return nil, remaining(now)
      end
    end
  end
  ctx.cost_hold = { names = names, price = price }
  return true
end

--- Gives back what a call held: it does not count.
function _M.release(ctx)
  local hold = ctx.cost_hold
  if hold then
    ctx.cost_hold = nil
    change(hold.names, -hold.price)
  end
end

--- Notes that the costs count what a call held.
function _M.settle(ctx)
  local hold = ctx.cost_hold
  if hold then
    ctx.cost_hold = nil
    for _, name in ipairs(hold.names) do
      settled[name] = (settled[name] or 0) + hold.price
    end
  end
end

--- Runs after the costs reached the shared dictionary. In this order, a report made
-- meanwhile finds too much spent, and never too little. The next one corrects it.
function _M.flush()
  local amounts = settled
  settled = {}
  for name, amount in pairs(amounts) do
    ledger.add(COUNTED .. name, amount)
  end
end

--- Notes what the costs hold just before a report.
function _M.mark(budgets)
  local dict, now = ngx.shared.soaig_costs, ngx.time()
  for _, budget in ipairs(budgets) do
    local name = name_of(budget, now)
    dict:set(REPORTED .. name, dict:get(COUNTED .. name) or 0, remaining(now))
  end
end

--- Reads the answer of the control plane to the last report: what was spent in a month,
-- by identifier of budget. Returns false when it is not readable.
function _M.receive(text)
  local answer = cjson.decode(text or "")
  if type(answer) ~= "table" or type(answer.spent) ~= "table" then
    return false
  end
  local dict = ngx.shared.soaig_costs
  local kept = remaining(ngx.time())
  for id, spent in pairs(answer.spent) do
    local name = id .. ":" .. tostring(answer.month)
    dict:set(BEFORE .. name, spent - (dict:get(REPORTED .. name) or 0), kept)
  end
  return true
end

return _M
