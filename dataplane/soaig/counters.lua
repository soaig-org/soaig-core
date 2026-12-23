--- Counters shared by the workers of a gateway and, on request, by gateways.
-- Requests only touch local memory. What they add to shared counters goes to
-- Redis in the background, several times per second, and the total of all
-- gateways comes back the same way. Between two exchanges, a gateway does not
-- see what the others count.
local dns = require "soaig.dns"
local redis = require "resty.redis"

local _M = {}

local SYNC_SECONDS = 0.25
local SYNCING_WORKER = 0
local TIMEOUT_MS = 1000
local BATCH = 1000

local WAITING = "!waiting"
local PENDING = "!pending:"
local LISTED = "!listed:"
local PREFIX = "soaig:"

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

--- Whether the gateways that ask for it count together.
function _M.are_shared()
  return settings ~= nil
end

function _M.get(key)
  return ngx.shared.soaig_counters:get(key) or 0
end

--- Keeps a change for the next exchange. The mark puts a counter only once on
-- the list, whatever the sign of the changes.
local function postpone(dict, key, amount, ttl)
  dict:incr(PENDING .. key, amount, 0, ttl)
  if dict:add(LISTED .. key, true, ttl) and not dict:rpush(WAITING, ttl .. " " .. key) then
    dict:delete(LISTED .. key)
  end
end

--- Adds to a counter and returns its value, or nil and a message. `ttl` is in
-- seconds and applies when the counter is created.
function _M.add(key, amount, ttl, shared)
  if amount - amount ~= 0 then
    -- NaN or infinite: the counter could never come back from it.
    return nil, "the amount is not a finite number"
  end
  local dict = ngx.shared.soaig_counters
  local value, err = dict:incr(key, amount, 0, ttl)
  if value and shared and settings then
    postpone(dict, key, amount, ttl)
  end
  return value, err
end

local function connect()
  local address, err = dns.resolve(settings.host)
  if not address then
    return nil, err
  end
  local client = redis:new()
  client:set_timeouts(TIMEOUT_MS, TIMEOUT_MS, TIMEOUT_MS)
  local ok
  ok, err = client:connect(address, settings.port, {
    ssl = settings.tls,
    ssl_verify = settings.tls,
    server_name = settings.host,
    username = settings.user,
    password = settings.password,
    db = settings.database,
    pool = "soaig_counters",
  })
  if not ok then
    return nil, err
  end
  return client
end

--- Adds the local changes to Redis. Returns the totals, or nil and a message.
local function exchange(changes)
  local client, err = connect()
  if not client then
    return nil, err
  end
  client:init_pipeline(#changes * 2)
  for _, change in ipairs(changes) do
    client:incrby(PREFIX .. change.key, change.amount)
    client:expire(PREFIX .. change.key, change.ttl)
  end
  local results
  results, err = client:commit_pipeline()
  if not results then
    client:close()
    return nil, err
  end
  client:set_keepalive(60000, 1)
  local totals = {}
  for i in ipairs(changes) do
    local total = results[i * 2 - 1]
    if type(total) == "table" then
      return nil, total[2]
    end
    totals[i] = total
  end
  return totals
end

local function take(dict)
  local changes = {}
  while #changes < BATCH do
    local item = dict:lpop(WAITING)
    if not item then
      break
    end
    local ttl, key = item:match("^(%d+) (.*)$")
    -- In this order, a change made meanwhile puts the counter on the list again.
    dict:delete(LISTED .. key)
    local amount = dict:get(PENDING .. key)
    if amount then
      dict:incr(PENDING .. key, -amount)
      changes[#changes + 1] = { key = key, amount = amount, ttl = tonumber(ttl) }
    end
  end
  return changes
end

--- Exchanges one batch with Redis. Returns the number of counters updated.
function _M.sync()
  local dict = ngx.shared.soaig_counters
  local changes = take(dict)
  if #changes == 0 then
    return 0
  end
  local totals, err = exchange(changes)
  if not totals then
    -- Count alone in the meantime, and try again with the same changes.
    for _, change in ipairs(changes) do
      postpone(dict, change.key, change.amount, change.ttl)
    end
    return nil, err
  end
  for i, change in ipairs(changes) do
    -- Requests went on being counted during the exchange.
    local expected = totals[i] + (dict:get(PENDING .. change.key) or 0)
    dict:incr(change.key, expected - (dict:get(change.key) or 0), 0, change.ttl)
  end
  return #changes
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

function _M.init_worker()
  if not settings or ngx.worker.id() ~= SYNCING_WORKER then
    return
  end
  local running = false
  local next_message = 0
  assert(ngx.timer.every(SYNC_SECONDS, function(premature)
    if running or premature then
      return
    end
    running = true
    local ok, count, err
    repeat
      ok, count, err = pcall(_M.sync)
    until not ok or count ~= BATCH
    running = false
    err = not ok and count or err
    if err and ngx.now() >= next_message then
      next_message = ngx.now() + 10
      ngx.log(ngx.ERR, "quotas are not shared, Redis does not answer: ", err)
    end
  end))
end

return _M
