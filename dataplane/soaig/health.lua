--- Active health checks of upstream targets.
-- One worker sends the checks and shares the results. Every worker copies them
-- each second to its own targets, so that the balancer only reads a field.
local http = require "soaig.http"

local _M = {}

local TICK_SECONDS = 1
local CHECKING_WORKER = 0

local UP, DOWN = 1, 0

-- By target: { next, running, failures, successes }. Only in the checking worker.
local checks = {}

local function key_of(upstream, target)
  return upstream.id .. "|" .. target.host .. ":" .. target.port
end

local function each_target(snapshot, callback)
  for _, upstream in ipairs(snapshot and snapshot.checked_upstreams or {}) do
    for _, target in ipairs(upstream.targets) do
      callback(upstream, target, key_of(upstream, target))
    end
  end
end

--- Copies the shared results to the targets of this worker.
function _M.sync(snapshot)
  local dict = ngx.shared.soaig_health
  each_target(snapshot, function(_, target, key)
    target.down = dict:get(key) == DOWN
  end)
end

local function passes(check, target)
  local address = target.host:find(":", 1, true) and "[" .. target.host .. "]" or target.host
  local response, err = http.request(check.protocol .. "://" .. address .. ":" .. target.port .. check.path, {
    timeout = check.timeout * 1000,
    host = check.host,
    -- A new connection each time: a server that accepts none is not healthy.
    keepalive = false,
  })
  if not response then
    return false, err
  end
  return response.status < 400, "status " .. response.status
end

local function run(premature, upstream, target, key, state)
  if premature then
    return
  end
  local check = upstream.health_check
  local completed, healthy, reason = pcall(passes, check, target)
  if not completed then
    healthy, reason = false, healthy
  end
  state.running = false

  local dict = ngx.shared.soaig_health
  local was = dict:get(key) or UP
  local now = was
  if healthy then
    state.successes, state.failures = state.successes + 1, 0
    if was == DOWN and state.successes >= check.healthy_after then
      now = UP
      ngx.log(ngx.NOTICE, "target ", target.host, ":", target.port, " of upstream ", upstream.name, " is healthy again")
    end
  else
    state.failures, state.successes = state.failures + 1, 0
    if was == UP and state.failures >= check.unhealthy_after then
      now = DOWN
      ngx.log(ngx.WARN, "target ", target.host, ":", target.port, " of upstream ", upstream.name, " is unhealthy: ", reason)
    end
  end
  -- Results of targets that left the configuration disappear by themselves.
  dict:set(key, now, 3 * (check.interval + check.timeout))
end

--- Starts the checks that are due.
function _M.check(snapshot)
  local now = ngx.now()
  local kept = {}
  each_target(snapshot, function(upstream, target, key)
    local interval = upstream.health_check.interval
    -- The first checks are spread, so that they do not all start together.
    local state = checks[key] or { next = now + math.random() * interval, failures = 0, successes = 0 }
    kept[key] = state
    if now >= state.next and not state.running then
      state.next, state.running = now + interval, true
      local ok, err = ngx.timer.at(0, run, upstream, target, key, state)
      if not ok then
        state.running = false
        ngx.log(ngx.ERR, "health check not started: ", err)
      end
    end
  end)
  checks = kept
end

--- Results for the status and the metrics of the node.
function _M.report(snapshot)
  local report = {}
  each_target(snapshot, function(upstream, target)
    report[#report + 1] = { upstream = upstream.name, target = target.host .. ":" .. target.port, healthy = not target.down }
  end)
  return report
end

-- `current` returns the active snapshot.
function _M.init_worker(current)
  assert(ngx.timer.every(TICK_SECONDS, function(premature)
    if premature then
      return
    end
    local snapshot = current()
    if ngx.worker.id() == CHECKING_WORKER then
      _M.check(snapshot)
    end
    _M.sync(snapshot)
  end))
end

return _M
