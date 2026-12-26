--- How long an answer may be given again, by the rules of RFC 9111 for a cache that
-- several clients share.
local _M = {}

-- What a service answers in these cases does not depend on a passing failure.
local STATUSES = { [200] = true, [301] = true, [308] = true }

local function joined(value)
  return type(value) == "table" and table.concat(value, ",") or value or ""
end

--- Reads "max-age=60, public" as { ["max-age"] = "60", public = "" }.
local function directives(header)
  local found = {}
  for name, value in joined(header):lower():gmatch('([%w-]+)%s*=?%s*"?([^",]*)') do
    found[name] = value
  end
  return found
end

--- Seconds that the service gives to its answer, or nil when it says nothing. What
-- cannot be read counts as already over.
local function announced(control, expires)
  local age = control["s-maxage"] or control["max-age"]
  if age then
    return tonumber(age) or 0
  end
  if expires then
    return (ngx.parse_http_time(joined(expires)) or 0) - ngx.time()
  end
end

--- True when the service forbids to store the answer, or when it is for one client or
-- one moment: a cookie, a stream of events.
local function is_forbidden(headers, control)
  return control["no-store"] or control.private or headers["set-cookie"]
    or joined(headers["content-type"]):lower():find("^text/event%-stream")
end

--- Seconds to keep an answer, 0 when it must not be kept. `ttl` is for the services
-- that say nothing. When it is `forced`, it replaces what they say of the duration.
function _M.seconds(answer, ttl, forced)
  local headers = answer.headers
  local control = directives(headers["cache-control"])
  if not STATUSES[answer.status] or is_forbidden(headers, control) then
    return 0
  end
  if forced then
    return ttl
  end
  -- It asks to check the answer again each time, which this cache cannot do.
  if control["no-cache"] then
    return 0
  end
  local seconds = announced(control, headers.expires) or ttl
  -- Another cache may already have kept it for a while.
  return math.max(0, seconds - (tonumber(headers.age) or 0))
end

return _M
