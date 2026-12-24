--- Counters shared by the workers of a gateway and, on request, by gateways.
-- Requests only touch local memory. What they add to shared counters goes to
-- Redis in the background, several times per second, and the total of all
-- gateways comes back the same way. Between two exchanges, a gateway does not
-- see what the others count.
local redis = require "soaig.redis"

local _M = {}

local SYNC_SECONDS = 0.25
local BATCH = 1000

local WAITING = "!waiting"
local PENDING = "!pending:"
local LISTED = "!listed:"
local PREFIX = "soaig:"

--- Whether the gateways that ask for it count together.
function _M.are_shared()
  return redis.is_configured()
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
  if value and shared and redis.is_configured() then
    postpone(dict, key, amount, ttl)
  end
  return value, err
end

--- Adds the local changes to Redis. Returns its answer for each change, a total or
-- { false, message }. Returns nil and a message when nothing is known of any of them.
local function exchange(changes)
  local client, err = redis.connect()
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
  redis.release(client)
  local answers = {}
  for i in ipairs(changes) do
    answers[i] = results[i * 2 - 1]
  end
  return answers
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
  local answers, err = exchange(changes)
  for i, change in ipairs(changes) do
    local answer = answers and answers[i]
    if type(answer) == "number" then
      -- Requests went on being counted during the exchange.
      local expected = answer + (dict:get(PENDING .. change.key) or 0)
      dict:incr(change.key, expected - (dict:get(change.key) or 0), 0, change.ttl)
    else
      -- Count alone in the meantime, and try again. Not with the other changes, which
      -- Redis would add twice.
      err = answer and answer[2] or err
      postpone(dict, change.key, change.amount, change.ttl)
    end
  end
  if err then
    return nil, err
  end
  return #changes
end

function _M.init_worker()
  redis.every(SYNC_SECONDS, "quotas are not shared", function()
    local count, err
    repeat
      count, err = _M.sync()
    until count ~= BATCH
    return count, err
  end)
end

return _M
