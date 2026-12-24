--- Clients that a workspace refuses for a while, because of what they did.
-- The bans are in the memory of the gateway. With SOAIG_REDIS_URL, the gateways also
-- write them in a stream of Redis, where each one reads those of the others: a request
-- never waits for it. A ban ends by itself, or when an editor lifts it: the snapshot
-- then holds the time from which the older ones do not count any more.
local cjson = require "cjson.safe"
local redis = require "soaig.redis"

local _M = {}

local SYNC_SECONDS = 1
local STREAM = "soaig:bans"
-- Bans kept in Redis, for the gateways that start.
local STREAM_LENGTH = 10000
local BATCH = 1000
-- The control plane receives them at each report: it must stay small.
local MAX_REPORTED = 1000

-- Keys of the dictionary that are not bans.
local WAITING = "!waiting"
local CLAIM = "!claim:"

-- Set once a plugin of the configuration bans: the others need no exchange.
local used = false
-- Where the reading of the stream stopped.
local last_read = "0"

--- Key of a client in the bans, and in the ones that a snapshot lifts.
function _M.key(workspace, address)
  return workspace .. "|" .. address
end

function _M.use()
  used = true
end

--- Reads a ban, unless it was lifted.
local function read(snapshot, key)
  local ban = cjson.decode(ngx.shared.soaig_bans:get(key) or "")
  return ban and ban.banned_at > (snapshot.lifted_bans[key] or 0) and ban or nil
end

--- What is known of a client in a workspace:
--   workspace, address
--   ban     the current ban, or nil
--   bans    how many it had lately, with the current one
--   since   when the last one began or was lifted, 0 when there was none
function _M.find(snapshot, workspace, address)
  local key = _M.key(workspace, address)
  local last = read(snapshot, key)
  return {
    workspace = workspace,
    address = address,
    ban = last and last.expires_at > ngx.time() and last or nil,
    bans = last and last.bans or 0,
    since = last and last.banned_at or snapshot.lifted_bans[key] or 0,
  }
end

--- Keeps a ban, unless one is known that began after `since`.
local function store(ban, text, since)
  local dict, now = ngx.shared.soaig_bans, ngx.time()
  local key = _M.key(ban.workspace, ban.address)
  local known = cjson.decode(dict:get(key) or "")
  if ban.forgotten_at <= now or known and known.banned_at > since then
    return false
  end
  -- A full dictionary forgets the oldest ones.
  dict:set(key, text, ban.forgotten_at - now)
  return true
end

--- Keeps a ban that another gateway decided, unless a later one is known.
local function receive(text)
  local ban = cjson.decode(text)
  store(ban, text, ban.banned_at)
end

--- Bans a client that _M.find described, with its `country` when it is known. `ban` holds:
--   duration     in seconds
--   memory       how long the ban counts in `bans` after its end, in seconds
--   route        name of the route where it was decided
--   attacks      how many attacks led to it, or 0
--   refusals     how many requests over a limit led to it, if it is for them
--   abuse_score  what a public list says of the address, if it was asked
-- Returns the ban, or nil when the client was already banned since it was described.
function _M.add(client, ban)
  local now = ngx.time()
  local entry = {
    workspace = client.workspace, address = client.address, country = client.country, route = ban.route,
    attacks = ban.attacks, refusals = ban.refusals, abuse_score = ban.abuse_score, bans = client.bans + 1,
    banned_at = now, expires_at = now + ban.duration, forgotten_at = now + ban.duration + ban.memory,
  }
  local text = cjson.encode(entry)
  if not store(entry, text, client.since) then
    return nil
  end
  if redis.is_configured() then
    ngx.shared.soaig_bans:rpush(WAITING, text)
  end
  return entry
end

--- Lets one request at a time decide about a client, for so many seconds. Returns
-- whether it is this one.
function _M.claim(client, seconds)
  return (ngx.shared.soaig_bans:add(CLAIM .. _M.key(client.workspace, client.address) .. "|" .. client.since, true, seconds))
end

--- Makes a claim last that many seconds from now.
function _M.hold(client, seconds)
  ngx.shared.soaig_bans:set(CLAIM .. _M.key(client.workspace, client.address) .. "|" .. client.since, true, seconds)
end

local function take(dict)
  local texts = {}
  while #texts < BATCH do
    local text = dict:lpop(WAITING)
    if not text then
      break
    end
    texts[#texts + 1] = text
  end
  return texts
end

--- Writes these bans, and returns the entries of the stream after the last one read.
local function exchange(texts)
  local client, err = redis.connect()
  if not client then
    return nil, err
  end
  client:init_pipeline(#texts + 1)
  for _, text in ipairs(texts) do
    client:xadd(STREAM, "MAXLEN", "~", STREAM_LENGTH, "*", "ban", text)
  end
  client:xread("COUNT", BATCH, "STREAMS", STREAM, last_read)
  local results
  results, err = client:commit_pipeline()
  if not results then
    client:close()
    return nil, err
  end
  redis.release(client)
  for _, result in ipairs(results) do
    -- An error of a command is { false, message }.
    if type(result) == "table" and result[1] == false then
      return nil, result[2]
    end
  end
  local streams = results[#results]
  return type(streams) == "table" and streams[1][2] or {}
end

--- Exchanges the new bans with the other gateways. Returns how many were read.
function _M.sync()
  local dict = ngx.shared.soaig_bans
  local texts = take(dict)
  local entries, err = exchange(texts)
  if not entries then
    for _, text in ipairs(texts) do
      dict:rpush(WAITING, text)
    end
    return nil, err
  end
  for _, entry in ipairs(entries) do
    -- An entry that this version does not understand must not stop the next ones.
    pcall(receive, entry[2][2])
    last_read = entry[1]
  end
  return #entries
end

function _M.init_worker()
  redis.every(SYNC_SECONDS, "bans are not shared", function()
    local count, err
    repeat
      count, err = 0, nil
      if used then
        count, err = _M.sync()
      end
    until count ~= BATCH
    return count, err
  end)
end

--- The current bans, the latest first.
function _M.report(snapshot)
  local report, now = {}, ngx.time()
  for _, key in ipairs(snapshot and ngx.shared.soaig_bans:get_keys(0) or {}) do
    local ban = key:sub(1, 1) ~= "!" and read(snapshot, key)
    if ban and ban.expires_at > now then
      ban.forgotten_at = nil
      report[#report + 1] = ban
    end
  end
  table.sort(report, function(a, b) return a.banned_at > b.banned_at end)
  for i = #report, MAX_REPORTED + 1, -1 do
    report[i] = nil
  end
  return setmetatable(report, cjson.array_mt)
end

return _M
