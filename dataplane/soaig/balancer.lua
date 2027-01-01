--- Target selection and connection to the upstream.
local balancer = require "ngx.balancer"
local dns = require "soaig.dns"
local load = require "soaig.load"
local sessions = require "soaig.sessions"

local _M = {}

local KEEPALIVE_SECONDS = 60
local KEEPALIVE_REQUESTS = 10000

local counters = setmetatable({}, { __mode = "k" })

--- Next target in the rotation, without those that fail their health checks.
-- When all of them do, the checks are more likely to be wrong than the whole
-- service: every target is used.
function _M.next_target(service)
  local sequence = service.targets
  local size = #sequence
  if size <= 1 then
    return sequence[1]
  end
  local index = counters[service] or math.random(size)
  local chosen
  for _ = 1, size do
    index = index % size + 1
    if not sequence[index].down then
      chosen = index
      break
    end
  end
  chosen = chosen or index % size + 1
  counters[service] = chosen
  return sequence[chosen]
end

--- Timeouts and retries: a route may change those of its service, but says nothing
-- of the others.
local function limits(ctx)
  return ctx.service == ctx.route.service and ctx.route or ctx.service
end

--- Keeps this target for the request, or the first of the next ones whose address is in
-- memory. A name that DNS does not know must not hold the requests, nor fail them, while
-- other targets work. Returns nil when there is none.
local function choose_known(ctx, target)
  for _ = 1, #ctx.service.targets do
    local address = dns.known(target.host)
    if address then
      ctx.target, ctx.address = target, address
      return true
    end
    target = _M.next_target(ctx.service)
  end
end

--- Chooses the target whose turn it is. Returns nil and a message when none has an address.
local function choose_in_turn(ctx)
  local service = ctx.service
  local target = _M.next_target(service)
  if not target then
    return nil, "no target available"
  end
  if not choose_known(ctx, target) then
    local address, err = dns.resolve(target.host)
    if address then
      ctx.target, ctx.address = target, address
    elseif not choose_known(ctx, target) then
      return nil, "cannot resolve " .. target.host .. ": " .. tostring(err)
    end
  end
  return true
end

--- Retries happen in a phase that cannot query DNS: warm the other targets.
local function warm_others(ctx)
  local service = ctx.service
  if limits(ctx).retries > 0 and #service.distinct_targets > 1 then
    for _, other in ipairs(service.distinct_targets) do
      if other ~= ctx.target then
        dns.known(other.host)
      end
    end
  end
end

--- Chooses the first target in the access phase, where DNS queries can yield.
function _M.prepare(ctx)
  load.leave(ctx)
  local target, address = sessions.find(ctx)
  if target then
    ctx.target, ctx.address = target, address
  else
    local ok, err = choose_in_turn(ctx)
    if not ok then
      return nil, err
    end
    load.prefer_least(ctx)
  end
  load.enter(ctx)
  warm_others(ctx)
  return true
end

--- Takes the next target in turn: the one that fails at once is also the least busy.
local function choose_retry(ctx)
  local failed = ctx.target
  for _ = 1, #ctx.service.targets do
    local target = _M.next_target(ctx.service)
    if target ~= failed then
      local address = dns.cached(target.host)
      if address then
        ctx.target, ctx.address = target, address
        return
      end
    end
  end
  ctx.address = dns.cached(failed.host) or ctx.address
end

--- Runs in balancer_by_lua, once per attempt.
function _M.run()
  local ctx = ngx.ctx.soaig
  local service, limit = ctx.service, limits(ctx)
  if ctx.attempts then
    ctx.attempts = ctx.attempts + 1
    load.leave(ctx)
    choose_retry(ctx)
    load.enter(ctx)
  else
    ctx.attempts = 1
    if limit.retries > 0 then
      assert(balancer.set_more_tries(limit.retries))
    end
    assert(balancer.set_timeouts(limit.connect_timeout, limit.write_timeout, limit.read_timeout))
  end

  -- The name of the connection pool holds the host, and the certificate that the gateway
  -- shows: two TLS services behind the same address never share a connection.
  local pool = ctx.identity and service.pool .. "|" .. ctx.identity.id or service.pool
  local ok, err = balancer.set_current_peer(ctx.address, ctx.target.port, pool)
  if not ok then
    ngx.log(ngx.ERR, "cannot set the upstream peer: ", err)
    return ngx.exit(502)
  end
  ok, err = balancer.enable_keepalive(KEEPALIVE_SECONDS, KEEPALIVE_REQUESTS)
  if not ok then
    ngx.log(ngx.ERR, "cannot enable upstream keepalive: ", err)
  end
end

return _M
