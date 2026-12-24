--- Keeps an API available for the clients that it knows, for the time of an attack. The
-- others are slowed down, or refused. It stops by itself at the time of its configuration,
-- which each gateway holds: nobody has to be there, not even the control plane.
local soaig = require "soaig"

-- After the authentication, which tells who has a key, and before the quotas.
local _M = { name = "under-attack", version = "0.1.0", priority = 945 }

local REFUSED = "soaig_under_attack_refused_total"
local MAX_KEY_LENGTH = 512
local ADDRESS_SECONDS = 10
local TOTAL_SECONDS = 1

soaig.metrics.define(REFUSED, "counter", "Requests without a key refused by the plugin under-attack.")

--- Days from 1970-01-01 to a date. The years begin in March: a leap day comes last.
local function days_since_1970(year, month, day)
  if month <= 2 then
    year, month = year - 1, month + 12
  end
  return 365 * year + math.floor(year / 4) - math.floor(year / 100) + math.floor(year / 400)
    + math.floor((153 * (month - 3) + 2) / 5) + day - 719469
end

--- Seconds since 1970 of a date such as 2030-01-31T18:00:00Z or 2030-01-31T19:00:00+01:00.
-- The schema has checked its form.
local function seconds_of(date)
  local year, month, day, hour, minute, second, zone =
    date:match("^(%d+)-(%d+)-(%d+)[Tt](%d+):(%d+):(%d+)%.?%d*(.+)$")
  if not year then
    return nil, "invalid date " .. date
  end
  local seconds = days_since_1970(tonumber(year), tonumber(month), tonumber(day)) * 86400
    + hour * 3600 + minute * 60 + second
  local sign, hours, minutes = zone:match("^([+-])(%d+):(%d+)$")
  if not sign then
    return seconds
  end
  local offset = hours * 3600 + minutes * 60
  return sign == "+" and seconds - offset or seconds + offset
end

function _M.prepare(config)
  local never, err = soaig.addresses.ranges(config.never)
  if not never then
    return nil, err
  end
  local ends_at = math.huge
  if config.ends_at then
    ends_at, err = seconds_of(config.ends_at)
    if not ends_at then
      return nil, err
    end
  end
  return {
    ends_at = ends_at,
    refuse = config.refuse,
    requests = config.requests,
    connections = config.connections,
    total = config.total,
    header_names = config.header_names,
    never = never,
    private_addresses = config.private_addresses,
  }
end

--- Whether the client is known: its address is in the list, the plugins before this one
-- accepted its credential or, on a route open to all, it sends a key of the workspace all the same.
local function is_known(conf, address)
  if soaig.credentials.accepted() or (address and soaig.addresses.within(conf.never, address)) then
    return true
  end
  for _, name in ipairs(conf.header_names) do
    local value = soaig.request.header(name)
    local key = value and (value:match("^[Bb]earer%s+(.+)$") or value)
    if key and #key <= MAX_KEY_LENGTH and soaig.credentials.is_valid("key-auth", soaig.crypto.sha256(key)) then
      return true
    end
  end
  return false
end

--- Counts a request in the current window. Returns whether it fits. Never blocks traffic
-- because memory is full.
local function fits(key, limit, seconds)
  local window = math.floor(ngx.now() / seconds)
  local current, err = soaig.counters.add(key .. ":" .. window, 1, seconds * 2)
  if not current then
    soaig.log.error("under-attack: request not counted: ", err)
  end
  return not current or current <= limit
end

local function refuse(conf, status, message, retry_after)
  soaig.findings.record(conf, { finding = "under_attack", refused = true })
  soaig.metrics.inc(REFUSED, soaig.metrics.labels({ { "workspace", soaig.route.get().workspace } }))
  return soaig.response.error(status, "under_attack", message, { ["Retry-After"] = retry_after })
end

--- Whether one address stays below its limits.
local function limit_address(conf, base, client)
  if not fits(base .. client, conf.requests, ADDRESS_SECONDS) then
    return false
  end
  local counter, err = soaig.counters.enter(base .. client .. ":open", conf.connections)
  if counter == nil then
    soaig.log.error("under-attack: request not counted: ", err)
  end
  soaig.state("under-attack").counter = counter or nil
  return counter ~= false
end

function _M.access(conf)
  if ngx.now() >= conf.ends_at then
    return
  end
  local address = soaig.addresses.parse(soaig.request.ip())
  if is_known(conf, address) then
    return
  end
  if conf.refuse then
    return refuse(conf, 503, "Only the clients with a key are served for now.")
  end
  local base = "attack:" .. conf._id .. ":"
  local is_limited = address and (conf.private_addresses or soaig.addresses.is_public(address))
  if is_limited and not limit_address(conf, base, soaig.addresses.holder(address)) then
    -- For the plugin ban.
    soaig.findings.note({ finding = "over_limit", refused = true })
    return refuse(conf, 429, "Too many requests without a key.", ADDRESS_SECONDS)
  end
  if not fits(base .. "total", conf.total, TOTAL_SECONDS) then
    return refuse(conf, 503, "Too many requests without a key, from all the clients.", ADDRESS_SECONDS)
  end
end

function _M.log()
  local counter = soaig.state("under-attack").counter
  if counter then
    soaig.counters.leave(counter)
  end
end

return _M
