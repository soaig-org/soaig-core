--- Local endpoints: health, node status, metrics and the reload command.
local activity = require "soaig.activity"
local cjson = require "cjson.safe"
local config = require "soaig.config"
local findings = require "soaig.findings"
local health = require "soaig.health"
local metrics = require "soaig.metrics"
local plugins = require "soaig.plugins"
local soaig = require "soaig"

local _M = {}

local started_at

local function reply(status, body)
  ngx.status = status
  ngx.header["Content-Type"] = "application/json"
  ngx.say(cjson.encode(body))
  return ngx.exit(status)
end

--- Runs in the master process, so that every worker gives the same answer.
function _M.init()
  started_at = ngx.time()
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

function _M.collect()
  local snapshot = config.current()
  return {
    version = soaig.version,
    started_at = started_at,
    snapshot = { version = config.applied_version(), last_error = config.last_error() },
    workers = ngx.worker.count(),
    connections_active = tonumber(ngx.var.connections_active) or 0,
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
  return reply(200, status)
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
  ngx.header["Content-Type"] = "text/plain; version=0.0.4; charset=utf-8"
  ngx.print(metrics.render({
    { name = "soaig_node_connections_active", help = "Open client connections.", value = status.connections_active },
    { name = "soaig_node_snapshot_version", help = "Version of the applied snapshot.", value = status.snapshot.version },
    { name = "soaig_target_healthy", help = "Result of the health checks: 1 healthy, 0 unhealthy.", samples = targets },
  }))
end

--- Applies the snapshot file. Only reachable on the local control socket.
function _M.reload()
  if ngx.req.get_method() ~= "POST" then
    return reply(405, { error = "use POST" })
  end
  local snapshot, err = config.reload()
  if not snapshot then
    ngx.log(ngx.ERR, "snapshot rejected: ", err)
    return reply(422, { error = err })
  end
  return reply(200, { version = snapshot.version })
end

return _M
