--- Connection to the Redis or Valkey that gateways share, named by SOAIG_REDIS_URL.
-- Only background work talks to it, and soaig.cache, which soon does without it.
local dns = require "soaig.dns"
local redis = require "resty.redis"

local _M = {}

local WORKER = 0
local TIMEOUT_MS = 1000
local KEEPALIVE_MS = 60000
local MESSAGE_SECONDS = 10

local settings

--- Reads redis://user:password@host:port/database, or rediss:// for TLS.
function _M.parse(url)
  local scheme, rest = url:match("^(rediss?)://(.+)$")
  if not scheme then
    return nil, "the address must start with redis:// or rediss://"
  end
  local access, address = rest:match("^(.*)@(.-)$")
  address = address or rest
  local host, port, database = address:match("^([^:/]+):?(%d*)/?(%d*)$")
  if not host then
    return nil, "the address must look like redis://user:password@host:6379/0"
  end
  local user, password = (access or ""):match("^([^:]*):?(.*)$")
  return {
    tls = scheme == "rediss",
    host = host,
    port = tonumber(port) or 6379,
    database = tonumber(database),
    user = user ~= "" and ngx.unescape_uri(user) or nil,
    password = password ~= "" and ngx.unescape_uri(password) or nil,
  }
end

--- Runs in the master process. A wrong address stops the gateway at startup.
function _M.init(url)
  settings = nil
  if url and url ~= "" then
    local parsed, err = _M.parse(url)
    if not parsed then
      error("SOAIG_REDIS_URL: " .. err, 0)
    end
    settings = parsed
  end
end

function _M.is_configured()
  return settings ~= nil
end

--- Returns a client, or nil and a message. What cannot wait gives its own `timeout_ms`,
-- and what comes from many requests its own `pool` of connections.
function _M.connect(timeout_ms, pool)
  local address, err = dns.resolve(settings.host)
  if not address then
    return nil, err
  end
  local client = redis:new()
  timeout_ms = timeout_ms or TIMEOUT_MS
  client:set_timeouts(timeout_ms, timeout_ms, timeout_ms)
  local ok
  ok, err = client:connect(address, settings.port, {
    ssl = settings.tls,
    ssl_verify = settings.tls,
    server_name = settings.host,
    username = settings.user,
    password = settings.password,
    db = settings.database,
    pool = pool or "soaig_redis",
  })
  if not ok then
    return nil, err
  end
  return client
end

--- Keeps the connection for the next exchange, among `size` ones, 1 by default.
function _M.release(client, size)
  client:set_keepalive(KEEPALIVE_MS, size or 1)
end

--- Calls `exchange` at regular intervals, in one worker and never twice at once. It
-- returns nil and a message when it fails, which is logged now and then with
-- `complaint`.
function _M.every(seconds, complaint, exchange)
  if not settings or ngx.worker.id() ~= WORKER then
    return
  end
  local running = false
  local next_message = 0
  assert(ngx.timer.every(seconds, function(premature)
    if running or premature then
      return
    end
    running = true
    local ok, result, err = pcall(exchange)
    running = false
    err = not ok and result or err
    if err and ngx.now() >= next_message then
      next_message = ngx.now() + MESSAGE_SECONDS
      ngx.log(ngx.ERR, complaint, ", Redis does not answer: ", err)
    end
  end))
end

return _M
