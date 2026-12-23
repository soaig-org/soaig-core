--- What each consumer used of its token budgets, for the Admin API. As for the
-- activity, each worker notes in its own memory and flushes to the shared dictionary
-- every second: the request path takes no lock. Only the places of the counters are kept
-- here. Their values and the limits are read for the report, so that both are current.
local cjson = require "cjson.safe"
local counters = require "soaig.counters"
local redis = require "soaig.redis"

local _M = {}

local FLUSH_SECONDS = 1
-- The control plane receives this at each report: it must stay small.
local MAX_ITEMS = 2000

local uses = {}

--- Notes that a consumer uses a budget. `use` holds:
--   plugin        identifier of the plugin in the configuration
--   consumer      identifier of the consumer
--   index         place of the budget in the configuration of the plugin
--   window        window of this budget
--   resets_at     end of the window, in seconds since 1970
--   last_used_at  now
-- `counter` is the name of the counter that holds what is used.
function _M.track(counter, use)
  uses[counter] = use
end

function _M.flush()
  local dict = ngx.shared.soaig_budgets
  local now = ngx.time()
  local new_uses = uses
  uses = {}
  -- A full dictionary forgets the oldest values: nothing here is worth an error.
  for counter, use in pairs(new_uses) do
    if use.resets_at > now then
      dict:set(counter, cjson.encode(use), use.resets_at - now)
    end
  end
end

function _M.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, function()
    _M.flush()
  end))
end

--- Joins a use to the configuration. Returns nil when the consumer, the plugin or the
-- budget left it since.
local function describe(snapshot, counter, use)
  local consumer, conf = snapshot.consumers[use.consumer], snapshot.plugins[use.plugin]
  local budget = conf and conf.budgets and conf.budgets[use.index]
  if not consumer or not budget or budget.window ~= use.window then
    return nil
  end
  return {
    workspace = consumer.workspace, consumer = consumer.name, plugin_id = use.plugin, window = use.window,
    limit = budget.tokens, used = math.max(0, counters.get(counter)), resets_at = use.resets_at,
    shared = conf.shared and redis.is_set(), last_used_at = use.last_used_at,
  }
end

--- The budgets used in their current window. The closest to their limit come first.
function _M.report(snapshot)
  local dict, report = ngx.shared.soaig_budgets, {}
  for _, counter in ipairs(snapshot and dict:get_keys(0) or {}) do
    local use = cjson.decode(dict:get(counter) or "")
    report[#report + 1] = use and describe(snapshot, counter, use)
  end
  table.sort(report, function(a, b) return a.used / a.limit > b.used / b.limit end)
  for i = #report, MAX_ITEMS + 1, -1 do
    report[i] = nil
  end
  return setmetatable(report, cjson.array_mt)
end

return _M
