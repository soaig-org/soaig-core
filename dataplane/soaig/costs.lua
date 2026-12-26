--- Calls that have a price, and the tokens that they consumed, by month, for the Admin
-- API. As for the activity, each worker counts in its own memory and flushes to the shared
-- dictionary every second: the request path takes no lock. The dictionary holds totals
-- since nginx started, and the control plane adds what is new in them: a report that is
-- lost costs nothing.
local cost_budgets = require "soaig.cost_budgets"
local ledger = require "soaig.ledger"
local random = require "resty.random"
local to_hex = require("resty.string").to_hex

local _M = {}

local RUN_BYTES = 8
-- What the last worker waits for the agent, when the gateway stops.
local LAST_REPORT_SECONDS = 3
local POLL_SECONDS = 0.1

local RUN, SEQUENCE, EXITS = "run", "sequence", "exits"

local PER_CALL = '"price":%.14g,"currency":"%s"'
local PER_TOKEN = PER_CALL .. ',"provider":"%s","model":"%s","token_type":"%s"'
local TOKENS_IN_A_PRICE = 1e6

local lines = {}

--- Adds to a line of the report. `unit` is the field that holds the total.
local function count(owner, line, unit, amount)
  local key = owner .. line
  local found = lines[key]
  if not found then
    found = { count = 0, unit = unit }
    lines[key] = found
  end
  found.count = found.count + amount
end

--- Counts a call, and the tokens that it consumed, see soaig.costs.record. Returns what it
-- costs. Names are kept, and not identifiers: the cost of a consumer outlives it.
function _M.record(route, consumer, price, currency, tokens)
  -- The compiler only accepts names that need no escaping in JSON.
  local owner = ('"workspace":"%s","service":"%s","route":"%s","consumer":"%s",'):format(
    route.workspace, route.service.name, route.name, consumer and consumer.name or "")
  count(owner, PER_CALL:format(price, currency), "calls", 1)
  local cost = price
  for _, item in ipairs(tokens or {}) do
    count(owner, PER_TOKEN:format(item.price, currency, item.provider, item.model, item.kind), "tokens", item.count)
    cost = cost + item.price * item.count / TOKENS_IN_A_PRICE
  end
  return cost
end

function _M.flush()
  if not next(lines) then
    return
  end
  local dict = ngx.shared.soaig_costs
  local new_lines = lines
  lines = {}
  local month = os.date("!%Y-%m", ngx.time())
  for description, line in pairs(new_lines) do
    local total, err = ledger.add(('{"month":"%s",%s,"%s":'):format(month, description, line.unit), line.count)
    if not total then
      ngx.log(ngx.ERR, line.count, " ", line.unit, " are missing from the costs: ", err)
    end
  end
  -- After the totals: a report may hold more than its version says, never less.
  dict:incr(SEQUENCE, 1, 0)
  cost_budgets.flush()
end

--- Everything that was counted since the start, as a JSON list.
local function totals()
  local dict, items = ngx.shared.soaig_costs, {}
  for _, key in ipairs(dict:get_keys(0)) do
    local total = key:sub(1, 1) == "{" and dict:get(key)
    if total then
      items[#items + 1] = key .. ("%d}"):format(total)
    end
  end
  return "[" .. table.concat(items, ",") .. "]"
end

--- Returns what was counted since the start, and its version. Nothing when no call has
-- a price, or when `known` is already this version. With `budgets`, the ones that may
-- stop calls, the report always asks what is spent.
function _M.report(known, budgets)
  if budgets then
    cost_budgets.mark()
  end
  local dict = ngx.shared.soaig_costs
  local run, sequence = dict:get(RUN), dict:get(SEQUENCE)
  local version = sequence and run .. "." .. sequence
  if version and version ~= known then
    local report = '{"run":"%s","sequence":%d,"items":%s,"budgets":%s}'
    return report:format(run, sequence, totals(), tostring(budgets ~= nil)), version
  end
  if budgets then
    -- The control plane ignores the counts of a report 0.
    return ('{"run":"%s","sequence":0,"items":[],"budgets":true}'):format(run), version
  end
  return nil
end

--- Runs in the master process, which keeps its dictionaries when it reads its
-- configuration again.
function _M.init()
  ngx.shared.soaig_costs:safe_add(RUN, to_hex(random.bytes(RUN_BYTES)))
end

--- Leaves a file to the agent, which removes it once the control plane has the counts.
-- Without the control plane, the file waits for the next start.
local function leave(folder, report)
  local name = folder .. "/costs-" .. ngx.shared.soaig_costs:get(RUN) .. ".json"
  local file, err = io.open(name .. ".new", "w")
  if not file then
    ngx.log(ngx.ERR, "the last costs are lost: ", err)
    return
  end
  file:write(report)
  file:close()
  os.rename(name .. ".new", name)
  for _ = 1, LAST_REPORT_SECONDS / POLL_SECONDS do
    file = io.open(name)
    if not file then
      return
    end
    file:close()
    -- The worker has nothing else to do, and ngx.sleep is not available here.
    os.execute("sleep " .. POLL_SECONDS)
  end
end

--- Runs when a worker stops, after its last request. `folder` is nil without an agent.
function _M.exit_worker(folder)
  _M.flush()
  local dict = ngx.shared.soaig_costs
  if dict:incr(EXITS, 1, 0) < ngx.worker.count() then
    return
  end
  dict:delete(EXITS)
  local report = _M.report()
  if report and folder then
    leave(folder, report)
  end
end

return _M
