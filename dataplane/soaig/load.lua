--- Requests in progress on each server, for the upstreams that prefer the least busy one.
-- All the workers of the gateway count together. Other gateways do not know these counts.
local counters = require "soaig.counters"
local dns = require "soaig.dns"

local _M = {}

local function key_of(target, address)
  return "load:" .. address .. ":" .. target.port
end

--- Requests in progress for the share of the traffic of an address. The addresses of one
-- target divide its weight.
local function load_of(target, address, addresses)
  return counters.in_progress(key_of(target, address)) * #addresses / target.weight
end

--- Calls `visit` on each item of a list, from a random one: among equals, the first of the
-- list must not get everything.
local function each_from_anywhere(list, visit)
  local size = #list
  local start = size > 1 and math.random(size) or 1
  for i = start, start + size - 1 do
    visit(list[(i - 1) % size + 1])
  end
end

--- Replaces the target whose turn it is by a less busy one, if any. The names that are not
-- in memory wait for their turn.
function _M.prefer_least(ctx)
  local service = ctx.service
  if not service.least_requests or ctx.target.down then
    return
  end
  local least = load_of(ctx.target, ctx.address, dns.addresses(ctx.target.host) or { ctx.address })
  if least == 0 then
    return
  end
  each_from_anywhere(service.distinct_targets, function(target)
    local addresses = target.weight > 0 and not target.down and dns.addresses(target.host)
    each_from_anywhere(addresses or {}, function(address)
      local load = load_of(target, address, addresses)
      if load < least then
        least, ctx.target, ctx.address = load, target, address
      end
    end)
  end)
end

--- Counts the request on its server.
function _M.enter(ctx)
  if ctx.service.least_requests then
    ctx.counted = counters.enter(key_of(ctx.target, ctx.address), math.huge)
  end
end

--- Ends what `enter` began, once the request is over or goes to another server.
function _M.leave(ctx)
  if ctx.counted then
    counters.leave(ctx.counted)
    ctx.counted = nil
  end
end

return _M
