--- The Redis or Valkey that the gateways may share, from SOAIG_REDIS_URL.
local dns = require "soaig.dns"
local redis = require "resty.redis"

local _M = {}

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

--- Whether the gateways can share something.
function _M.is_set()
  return settings ~= nil
end

--- Returns a client that reuses the connections of `pool`, or nil and a message.
function _M.connect(timeout_ms, pool)
  local address, err = dns.resolve(settings.host)
  if not address then
    return nil, err
  end
  local client = redis:new()
  client:set_timeouts(timeout_ms, timeout_ms, timeout_ms)
  local ok
  ok, err = client:connect(address, settings.port, {
    ssl = settings.tls,
    ssl_verify = settings.tls,
    server_name = settings.host,
    username = settings.user,
    password = settings.password,
    db = settings.database,
    pool = pool,
  })
  if not ok then
    return nil, err
  end
  return client
end

return _M
