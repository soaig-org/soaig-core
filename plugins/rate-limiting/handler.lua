--- Limits the number of requests over sliding windows.
-- The estimate weighs the previous fixed window by the part of it that still
-- falls in the sliding one, which needs two counters per limit. Counters are
-- shared by the workers of a node, not between nodes.
local soaig = require "soaig"

local ceil = math.ceil
local floor = math.floor

local _M = { name = "rate-limiting", version = "0.1.0", priority = 900 }

local SECONDS = { second = 1, minute = 60, hour = 3600, day = 86400 }

function _M.prepare(config)
  local limits = {}
  for i, limit in ipairs(config.limits) do
    limits[i] = { window = SECONDS[limit.window], limit = limit.limit, prefix = i .. ":" }
  end
  return { limits = limits, by = config.by, header_name = config.header_name, hide_headers = config.hide_headers }
end

local function identity(conf)
  local by = conf.by
  if by == "route" then
    return "route"
  end
  if by == "header" then
    local value = soaig.request.header(conf.header_name)
    if value then
      return "header:" .. soaig.crypto.sha256(value)
    end
  elseif by == "consumer" then
    local consumer = soaig.consumer.get()
    if consumer then
      return "consumer:" .. consumer.id
    end
  end
  -- Anonymous traffic is always counted per address.
  return "ip:" .. soaig.request.ip()
end

--- Counts the request in one window. Returns whether it fits.
local function hit(counters, key, limit, now)
  local window = limit.window
  local index = floor(now / window)
  local elapsed = now / window - index
  local current_key = key .. ":" .. index
  local previous = counters:get(key .. ":" .. (index - 1)) or 0
  local current, err = counters:incr(current_key, 1, 0, window * 2)
  if not current then
    -- Never block traffic because memory is full.
    soaig.log.error("rate-limiting: counter not updated: ", err)
    return true, limit.limit, 1, current_key
  end
  local used = previous * (1 - elapsed) + current
  local reset = ceil(window * (1 - elapsed))
  if used > limit.limit then
    counters:incr(current_key, -1)
    return false, 0, reset, current_key
  end
  return true, floor(limit.limit - used), reset, current_key
end

function _M.access(conf)
  local counters = ngx.shared.soaig_counters
  local now = ngx.now()
  -- Counters belong to the binding: a limit set on a service is shared by all of
  -- its routes.
  local base = conf._id .. ":" .. identity(conf) .. ":"
  local tightest, tightest_remaining, tightest_reset
  local counted = {}

  for i, limit in ipairs(conf.limits) do
    local fits, remaining, reset, counter = hit(counters, base .. limit.prefix, limit, now)
    if not fits then
      -- A refused request does not consume the other quotas.
      for _, key in ipairs(counted) do
        counters:incr(key, -1)
      end
      local headers = { ["Retry-After"] = reset }
      if not conf.hide_headers then
        headers["RateLimit-Limit"] = limit.limit
        headers["RateLimit-Remaining"] = 0
        headers["RateLimit-Reset"] = reset
      end
      return soaig.response.error(429, "rate_limited", "Too many requests.", headers)
    end
    counted[i] = counter
    if not tightest_remaining or remaining < tightest_remaining then
      tightest, tightest_remaining, tightest_reset = limit, remaining, reset
    end
  end

  if not conf.hide_headers then
    local state = soaig.state("rate-limiting")
    state.limit, state.remaining, state.reset = tightest.limit, tightest_remaining, tightest_reset
  end
end

function _M.header_filter()
  local state = soaig.state("rate-limiting")
  if state.limit then
    soaig.response.set_header("RateLimit-Limit", state.limit)
    soaig.response.set_header("RateLimit-Remaining", state.remaining)
    soaig.response.set_header("RateLimit-Reset", state.reset)
  end
end

return _M
