--- Limits how many requests one client has in progress at the same time. A request is
-- counted when it arrives, and until its answer is over.
local soaig = require "soaig"

-- After the bans, and before the authentication: a refusal must cost little.
local _M = { name = "connection-limiting", version = "0.1.0", priority = 1940 }

local REFUSED = "soaig_connections_refused_total"
-- A worker that crashes never gives back what it counted. With a counter for each hour,
-- this is forgotten after two hours at most, as are the streams that last longer.
local PERIOD = 3600

soaig.metrics.define(REFUSED, "counter", "Requests refused because their address has too many in progress.")

function _M.prepare(config)
  local never, err = soaig.addresses.ranges(config.never)
  if not never then
    return nil, err
  end
  return { connections = config.connections, never = never, private_addresses = config.private_addresses }
end

--- Name of the client to count, or nil when it has no limit. A private address is often
-- the one of a load balancer, which speaks for everybody.
local function client_of(conf)
  local address = soaig.addresses.parse(soaig.request.ip())
  if not address or soaig.addresses.within(conf.never, address) then
    return nil
  end
  if not conf.private_addresses and not soaig.addresses.is_public(address) then
    return nil
  end
  return soaig.addresses.holder(address)
end

local function leave(counter)
  soaig.counters.add(counter, -1, PERIOD * 2)
end

function _M.access(conf)
  local client = client_of(conf)
  if not client then
    return
  end
  local key = "connections:" .. conf._id .. ":" .. client .. ":"
  local period = math.floor(ngx.now() / PERIOD)
  local counter = key .. period
  local current, err = soaig.counters.add(counter, 1, PERIOD * 2)
  if not current then
    -- Never block traffic because memory is full.
    soaig.log.error("connection-limiting: request not counted: ", err)
    return
  end
  if current + soaig.counters.get(key .. (period - 1)) > conf.connections then
    leave(counter)
    -- For the plugin ban.
    soaig.findings.note({ finding = "over_limit", refused = true })
    soaig.metrics.inc(REFUSED, soaig.metrics.labels({ { "workspace", soaig.route.get().workspace } }))
    return soaig.response.error(429, "too_many_connections", "This address has too many requests in progress.",
      { ["Retry-After"] = 1 })
  end
  soaig.state("connection-limiting").counter = counter
end

function _M.log()
  local counter = soaig.state("connection-limiting").counter
  if counter then
    leave(counter)
  end
end

return _M
