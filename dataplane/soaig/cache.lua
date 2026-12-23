--- Texts that a gateway can lose without harm, in the memory of its workers and, on
-- request, in Redis for the other gateways.
local redis = require "soaig.redis"

local _M = {}

local PREFIX = "soaig:cache:"
local POOL = "soaig_cache"
local POOL_SIZE = 50
-- A request waits for the answer: one that is late is worth nothing.
local TIMEOUT_MS = 250
-- How long a worker does without Redis once it failed.
local PAUSE_SECONDS = 10

local resumes_at = 0

--- Runs a command. Returns nil when Redis has nothing to give, or is down.
local function run(command, ...)
  if not redis.is_configured() or ngx.now() < resumes_at then
    return nil
  end
  local client, err = redis.connect(TIMEOUT_MS, POOL)
  local value
  if client then
    value, err = client[command](client, ...)
  end
  if not value then
    if client then
      client:close()
    end
    resumes_at = ngx.now() + PAUSE_SECONDS
    ngx.log(ngx.ERR, "the cache is not shared, Redis does not answer: ", err)
    return nil
  end
  redis.release(client, POOL_SIZE)
  return value ~= ngx.null and value or nil
end

function _M.get(key, shared)
  return ngx.shared.soaig_cache:get(key) or shared and run("get", PREFIX .. key) or nil
end

local function send(premature, key, value, ttl)
  if not premature then
    run("set", PREFIX .. key, value, "EX", ttl)
  end
end

--- Returns false and a message when the text does not fit in the memory of the gateway.
function _M.set(key, value, ttl, shared)
  if shared and redis.is_configured() then
    -- The phases that read an answer cannot use the network.
    ngx.timer.at(0, send, key, value, math.ceil(ttl))
  end
  return ngx.shared.soaig_cache:set(key, value, ttl)
end

return _M
