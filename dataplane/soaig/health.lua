--- Active health checks of upstream targets.
-- One worker sends the checks and shares the results. Every worker copies them
-- each second to its own targets, so that the balancer only reads a field.
local dns = require "soaig.dns"
local http = require "soaig.http"

local _M = {}

local TICK_SECONDS = 1
local CHECKING_WORKER = 0

local UP, DOWN = 1, 0

local CONTROL_SOCKET = "/tmp/soaig/control.sock"
-- Messages of gRPC: a byte for the compression, four for the length, then protobuf.
local EMPTY_MESSAGE = "\0\0\0\0\0"
local SERVING = "\0\0\0\0\2\8\1"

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

local function in_url(host)
  return host:find(":", 1, true) and "[" .. host:gsub("[%[%]]", "") .. "]" or host
end

--- Calls a target whose authorities are not the public ones, through nginx, which checks it
-- as it checks a service.
local function request_trusted(upstream, target)
  local check = upstream.health_check
  local address, err = dns.resolve(target.host)
  if not address then
    return nil, err
  end
  local host = in_url(check.host)
  return http.request("http://localhost/check", {
    timeout = check.timeout * 1000,
    socket = CONTROL_SOCKET,
    headers = {
      Host = target.port == 443 and host or host .. ":" .. target.port,
      ["X-Soaig-Name"] = check.host,
      ["X-Soaig-Target"] = "https://" .. in_url(address) .. ":" .. target.port .. check.path,
      ["X-Soaig-Upstream"] = upstream.id,
    },
    ignore_body = true,
  })
end

--- What must sign the targets of an upstream, for nginx. Nil when this worker does not know it.
function _M.trust_of(snapshot, id)
  for _, upstream in ipairs(snapshot and snapshot.checked_upstreams or {}) do
    if upstream.id == id then
      return upstream.trust
    end
  end
end

local function request(upstream, target)
  if upstream.trust then
    return request_trusted(upstream, target)
  end
  local check = upstream.health_check
  return http.request(check.protocol .. "://" .. in_url(target.host) .. ":" .. target.port .. check.path, {
    timeout = check.timeout * 1000,
    host = check.host,
    -- The status is enough, and a stream would keep the check running for ever. It also
    -- makes a new connection each time: a server that accepts none is not healthy.
    ignore_body = true,
  })
end

--- Calls the health service that gRPC servers offer, through nginx.
local function passes_grpc(check, target)
  local address, err = dns.resolve(target.host)
  if not address then
    return false, err
  end
  local response
  response, err = http.request("http://" .. in_url(target.host) .. ":" .. target.port .. "/grpc.health.v1.Health/Check", {
    timeout = check.timeout * 1000,
    host = check.host,
    keepalive = false,
    socket = CONTROL_SOCKET,
    method = "POST",
    headers = {
      ["Content-Type"] = "application/grpc",
      ["X-Soaig-Target"] = check.protocol .. "://" .. in_url(address) .. ":" .. target.port,
    },
    body = EMPTY_MESSAGE,
  })
  if not response then
    return false, err
  end
  return response.body == SERVING, "the health service of gRPC does not answer SERVING"
end

local function passes(upstream, target)
  local check = upstream.health_check
  if check.protocol == "grpc" or check.protocol == "grpcs" then
    return passes_grpc(check, target)
  end
  local response, err = request(upstream, target)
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
  local completed, healthy, reason = pcall(passes, upstream, target)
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
