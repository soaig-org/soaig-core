--- Calls that have a price, by month, for the Admin API. As for the activity, each worker
-- counts in its own memory and flushes to the shared dictionary every second: the
-- request path takes no lock. The dictionary holds totals since nginx started, and the
-- control plane adds what is new in them: a report that is lost costs nothing.
local random = require "resty.random"
local to_hex = require("resty.string").to_hex

local _M = {}

local FLUSH_SECONDS = 1
local RUN_BYTES = 8
-- A month, then a week for a control plane that is away. The control plane remembers
-- its last report longer than that, see controlplane/store/costs.go.
local KEEP = 38 * 86400
-- What the last worker waits for the agent, when the gateway stops.
local LAST_REPORT_SECONDS = 3
local POLL_SECONDS = 0.1

local RUN, SEQUENCE, EXITS = "run", "sequence", "exits"

local calls = {}

--- Counts a call. Names are kept, and not identifiers: the cost of a consumer outlives it.
function _M.record(route, consumer, price, currency)
  local consumer_name = consumer and consumer.name or ""
  local key = table.concat({ route.id, consumer_name, price, currency }, "|")
  local call = calls[key]
  if not call then
    -- The compiler only accepts names that need no escaping in JSON.
    call = {
      count = 0,
      description = ('"workspace":"%s","service":"%s","route":"%s","consumer":"%s","price":%.14g,"currency":"%s"'):format(
        route.workspace, route.service.name, route.name, consumer_name, price, currency),
    }
    calls[key] = call
  end
  call.count = call.count + 1
end

--- Adds to a total. A full dictionary never forgets another one: this is money.
local function add(dict, key, count)
  local total, err = dict:incr(key, count)
  if not total then
    local added
    added, err = dict:safe_add(key, count, KEEP)
    if not added and err == "exists" then -- another worker was faster
      total, err = dict:incr(key, count)
    end
    total = total or added
  end
  if not total then
    ngx.log(ngx.ERR, count, " calls are missing from the costs: ", err)
  end
end

function _M.flush()
  if not next(calls) then
    return
  end
  local dict = ngx.shared.soaig_costs
  local new_calls = calls
  calls = {}
  local month = os.date("!%Y-%m", ngx.time())
  for _, call in pairs(new_calls) do
    add(dict, '{"month":"' .. month .. '",' .. call.description, call.count)
  end
  -- After the totals: a report may hold more than its version says, never less.
  dict:incr(SEQUENCE, 1, 0)
end

--- Returns what was counted since the start, and its version. Nothing when no call has
-- a price, or when `known` is already this version.
function _M.report(known)
  local dict, items = ngx.shared.soaig_costs, {}
  local sequence = dict:get(SEQUENCE)
  local version = sequence and dict:get(RUN) .. "." .. sequence
  if not version or version == known then
    return nil
  end
  for _, key in ipairs(dict:get_keys(0)) do
    local count = key:sub(1, 1) == "{" and dict:get(key)
    if count then
      items[#items + 1] = key .. (',"calls":%d}'):format(count)
    end
  end
  return ('{"run":"%s","sequence":%d,"items":[%s]}'):format(dict:get(RUN), sequence, table.concat(items, ",")), version
end

--- Runs in the master process, which keeps its dictionaries when it reads its
-- configuration again.
function _M.init()
  ngx.shared.soaig_costs:safe_add(RUN, to_hex(random.bytes(RUN_BYTES)))
end

function _M.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, function()
    _M.flush()
  end))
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
