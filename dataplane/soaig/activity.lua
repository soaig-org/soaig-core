--- What happened lately: how each service answered, and which consumers used it.
-- The agent sends it to the control plane, which joins the reports of every
-- gateway. As for the metrics, each worker counts in its own memory and flushes
-- to the shared dictionary every second: the request path takes no lock.
local cjson = require "cjson.safe"

local floor = math.floor

local _M = {}

local FLUSH_SECONDS = 1
-- Answers count for the current minute and the one before, so that a service
-- which works again soon looks like it.
local MINUTE = 60
local KEEP_ANSWERS = 2 * MINUTE
-- HTTP has no lasting connection: a consumer is active for this long after a request.
local KEEP_CONSUMER = 300
-- The control plane receives this at each report: it must stay small.
local MAX_ITEMS = 2000

local answers, uses = {}, {}

--- Counts a request meant for the service, once it is answered.
function _M.record(service, consumer, status)
  local answer = answers[service.id]
  if not answer then
    answer = { requests = 0, errors = 0 }
    answers[service.id] = answer
  end
  answer.requests = answer.requests + 1
  if status >= 500 then
    answer.errors, answer.status = answer.errors + 1, status
  end
  if consumer then
    local used = uses[consumer.id]
    if not used then
      used = {}
      uses[consumer.id] = used
    end
    used[service.id] = true
  end
end

local function requests_key(id, minute)
  return "requests|" .. minute .. "|" .. id
end

local function errors_key(id, minute)
  return "errors|" .. minute .. "|" .. id
end

local function status_key(id)
  return "status|" .. id
end

function _M.flush()
  local dict = ngx.shared.soaig_activity
  local now = ngx.time()
  local minute = floor(now / MINUTE)
  local new_answers, new_uses = answers, uses
  answers, uses = {}, {}
  -- A full dictionary forgets the oldest values: nothing here is worth an error.
  for id, answer in pairs(new_answers) do
    dict:incr(requests_key(id, minute), answer.requests, 0, KEEP_ANSWERS)
    if answer.errors > 0 then
      dict:incr(errors_key(id, minute), answer.errors, 0, KEEP_ANSWERS)
      dict:set(status_key(id), answer.status, KEEP_ANSWERS)
    end
  end
  for consumer, services in pairs(new_uses) do
    for service in pairs(services) do
      dict:set("use|" .. consumer .. "|" .. service, now, KEEP_CONSUMER)
    end
  end
end

function _M.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, function()
    _M.flush()
  end))
end

local function lately(dict, key, id, minute)
  return (dict:get(key(id, minute)) or 0) + (dict:get(key(id, minute - 1)) or 0)
end

local function count_down(targets)
  local down = 0
  for _, target in ipairs(targets) do
    if target.down then
      down = down + 1
    end
  end
  return down
end

--- Services that answered or that have health checks. Nothing is known of the others.
local function report_services(dict, services)
  local minute = floor(ngx.time() / MINUTE)
  local report = {}
  for id, service in pairs(services) do
    if #report == MAX_ITEMS then
      break
    end
    local requests = lately(dict, requests_key, id, minute)
    if requests > 0 or service.checked then
      local item = { workspace = service.workspace, name = service.name, requests = requests, errors = 0 }
      if requests > 0 then
        item.errors = lately(dict, errors_key, id, minute)
        item.last_error_status = item.errors > 0 and dict:get(status_key(id)) or nil
      end
      if service.checked then
        item.targets, item.unhealthy_targets = #service.distinct_targets, count_down(service.distinct_targets)
      end
      report[#report + 1] = item
    end
  end
  return report
end

local function report_consumers(dict, snapshot)
  local report = {}
  for _, key in ipairs(dict:get_keys(0)) do
    if #report == MAX_ITEMS then
      break
    end
    local consumer_id, service_id = key:match("^use|([^|]+)|(.+)$")
    -- Either may have left the configuration since.
    local consumer, service = snapshot.consumers[consumer_id], snapshot.services[service_id]
    local seen = consumer and service and dict:get(key)
    if seen then
      report[#report + 1] = {
        workspace = consumer.workspace, name = consumer.name, service = service.name, last_seen_at = seen,
      }
    end
  end
  return report
end

function _M.report(snapshot)
  local dict = ngx.shared.soaig_activity
  return {
    services = setmetatable(snapshot and report_services(dict, snapshot.services) or {}, cjson.array_mt),
    consumers = setmetatable(snapshot and report_consumers(dict, snapshot) or {}, cjson.array_mt),
  }
end

return _M
