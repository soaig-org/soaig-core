--- Local endpoints: health, node status, metrics and the reload command.
local activity = require "soaig.activity"
local bans = require "soaig.bans"
local budgets = require "soaig.budgets"
local certificates = require "soaig.certificates"
local cjson = require "cjson.safe"
local config = require "soaig.config"
local cost_budgets = require "soaig.cost_budgets"
local costs = require "soaig.costs"
local findings = require "soaig.findings"
local health = require "soaig.health"
local live = require "soaig.live"
local metrics = require "soaig.metrics"
local plugins = require "soaig.plugins"
local saturation = require "soaig.saturation"
local secrets = require "soaig.secrets"
local soaig = require "soaig"

local _M = {}

-- A request on its way to a service takes a second connection: when clients open half
-- of them, none is left. The warning must come before.
local MANY_CONNECTIONS = 0.4

local started_at, worker_connections

local function reply(status, body)
  ngx.status = status
  ngx.header["Content-Type"] = "application/json"
  ngx.say(cjson.encode(body))
  return ngx.exit(status)
end

--- Runs in the master process, so that every worker gives the same answer.
function _M.init(connections)
  started_at = ngx.time()
  worker_connections = tonumber(connections)
end

function _M.health()
  return reply(200, { status = "ok" })
end

--- A node is ready once it holds a configuration.
function _M.ready()
  local snapshot = config.current()
  if snapshot then
    return reply(200, { status = "ready", snapshot = snapshot.version })
  end
  return reply(503, { status = "waiting for a configuration" })
end

local function requests_by_class()
  local dict = ngx.shared.soaig_metrics
  local classes = {}
  for class = 1, 5 do
    classes[class .. "xx"] = dict:get('soaig_node_requests_total{class="' .. class .. 'xx"}') or 0
  end
  return classes
end

local function dictionary_usage()
  local usage = {}
  for _, name in ipairs({ "soaig_control", "soaig_counters", "soaig_health", "soaig_metrics" }) do
    local dict = ngx.shared[name]
    usage[name] = 1 - dict:free_space() / dict:capacity()
  end
  return usage
end

local function is_saturated(workers, connections, limit)
  for _, worker in ipairs(workers) do
    if worker.saturated then
      return true
    end
  end
  return connections >= limit * MANY_CONNECTIONS
end

function _M.collect()
  local snapshot = config.current()
  local connections = tonumber(ngx.var.connections_active) or 0
  local limit = ngx.worker.count() * worker_connections
  local load = saturation.report()
  return {
    version = soaig.version,
    started_at = started_at,
    snapshot = { version = config.applied_version(), last_error = config.last_error() },
    workers = ngx.worker.count(),
    worker_load = load,
    connections_active = connections,
    connections_limit = limit,
    saturated = is_saturated(load, connections, limit),
    requests = requests_by_class(),
    shared_memory = dictionary_usage(),
    plugins = plugins.versions(),
    targets = setmetatable(health.report(snapshot), cjson.array_mt),
  }
end

function _M.status()
  return reply(200, _M.collect())
end

--- The status for the agent. It names consumers, which the public port must not.
function _M.report()
  local status = _M.collect()
  local snapshot = config.current()
  status.activity = activity.report(snapshot)
  -- There, a control plane that does not know them yet keeps them private too.
  status.activity.findings = findings.report(snapshot)
  status.activity.budgets = budgets.report(snapshot)
  status.activity.missing_secrets = secrets.missing(snapshot)
  status.activity.bans = bans.report(snapshot)
  status.activity.certificates = certificates.report()
  for subject, items in pairs(plugins.reports()) do
    -- A plugin cannot replace what the gateway says itself.
    status.activity[subject] = status.activity[subject] or items
  end
  return reply(200, status)
end

--- The calls that have a price, for the agent. `version` is what it already sent.
function _M.costs()
  local snapshot = config.current()
  local report, version = costs.report(ngx.var.arg_version, snapshot and snapshot.cost_budgets)
  if not report then
    return ngx.exit(204)
  end
  ngx.header["X-Version"] = version
  ngx.print(report)
end

--- What every gateway spent of the budgets, as the control plane answered to the agent.
function _M.cost_budgets()
  ngx.req.read_body()
  return ngx.exit(cost_budgets.receive(ngx.req.get_body_data()) and 204 or 400)
end

--- Takes what somebody watches from the agent, and gives the requests that were captured.
function _M.live()
  ngx.req.read_body()
  local requests, skipped = live.exchange(ngx.req.get_body_data())
  if not requests then
    return ngx.exit(400)
  end
  if not requests[1] and not next(skipped) then
    return ngx.exit(204)
  end
  ngx.header["Content-Type"] = "application/json"
  ngx.print('{"requests":[' .. table.concat(requests, ",") .. '],"skipped":' .. cjson.encode(skipped) .. "}")
end

--- One gauge for each figure of the workers.
local function worker_gauges(load)
  local gauges = {
    { name = "soaig_worker_cpu_ratio", field = "cpu",
      help = "Share of one CPU that the worker used over the last minute." },
    { name = "soaig_worker_event_loop_lag_seconds", field = "event_loop_lag",
      help = "Average time that an event waited for the worker over the last minute." },
    { name = "soaig_worker_event_loop_lag_max_seconds", field = "event_loop_lag_max",
      help = "Longest time that an event waited for the worker over the last minute." },
    { name = "soaig_worker_saturated", field = "saturated",
      help = "1 when the worker was full over the last minute, or when it is stuck." },
  }
  for _, gauge in ipairs(gauges) do
    gauge.samples = {}
    for i, worker in ipairs(load) do
      local value = worker[gauge.field]
      if gauge.field == "saturated" then
        value = value and 1 or 0
      end
      gauge.samples[i] = { labels = metrics.labels({ { "worker", worker.id } }), value = value }
    end
  end
  return gauges
end

function _M.metrics()
  local status = _M.collect()
  local targets = {}
  for i, target in ipairs(status.targets) do
    targets[i] = {
      labels = metrics.labels({ { "upstream", target.upstream }, { "target", target.target } }),
      value = target.healthy and 1 or 0,
    }
  end
  local gauges = {
    { name = "soaig_node_connections_active", help = "Open client connections.", value = status.connections_active },
    { name = "soaig_node_connections_limit", help = "Connections that the workers can hold, services included.",
      value = status.connections_limit },
    { name = "soaig_node_snapshot_version", help = "Version of the applied snapshot.", value = status.snapshot.version },
    { name = "soaig_target_healthy", help = "Result of the health checks: 1 healthy, 0 unhealthy.", samples = targets },
  }
  for _, gauge in ipairs(worker_gauges(status.worker_load)) do
    gauges[#gauges + 1] = gauge
  end
  ngx.header["Content-Type"] = "text/plain; version=0.0.4; charset=utf-8"
  ngx.print(metrics.render(gauges))
end

--- Applies the snapshot file. Only reachable on the local control socket.
function _M.reload()
  if ngx.req.get_method() ~= "POST" then
    return reply(405, { error = "use POST" })
  end
  local snapshot, err, again = config.reload()
  if not snapshot then
    ngx.log(ngx.ERR, "snapshot rejected: ", err)
    return reply(again and 503 or 422, { error = err })
  end
  return reply(200, { version = snapshot.version })
end

return _M
