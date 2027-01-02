--- The requests that somebody watches in the portal, as the gateway answers them. Nothing
-- is captured the rest of the time: a request then costs one comparison. The agent gives
-- the watches every second and takes what was captured, see agent/app/live.go.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = {}

-- Without news from the agent, nobody watches any more.
local KEEP_WATCHES = 5
-- Requests of one second that a watch may take on this gateway: nobody reads more.
local MAX_PER_SECOND = 50
local MAX_PATH = 300

-- What a request tells. No header, no query and no body: secrets may be there.
local FIELDS = {
  "started_at", "duration", "request_id", "client", "country", "method", "host", "status", "workspace", "service",
  "route", "consumer",
}

-- The watches as this worker knows them, nil when there is none.
local watches, watches_text

--- Reads the watches again. Each worker does it every second.
function _M.refresh()
  local text = ngx.shared.soaig_live:get("watches")
  if text ~= watches_text then
    watches, watches_text = text and cjson.decode(text), text
  end
end

local function accepts(watch, ctx)
  if not watch.workspaces then
    return true
  end
  local route = ctx.route
  return route ~= nil and watch.workspaces[route.workspace] ~= nil
    and (not watch.service or watch.service == ctx.service.name) and (not watch.route or watch.route == route.name)
end

--- Counts a request for a watch. Returns false when the watch has enough of them.
local function take(dict, watch)
  local taken = dict:incr("taken|" .. watch.id .. "|" .. ngx.time(), 1, 0, 2)
  if taken and taken <= MAX_PER_SECOND then
    return true
  end
  dict:incr("skipped|" .. watch.id, 1, 0, KEEP_WATCHES)
  return false
end

local function describe()
  local summary, request = soaig.request.summary(), {}
  for _, field in ipairs(FIELDS) do
    request[field] = summary[field]
  end
  request.path = summary.path:sub(1, MAX_PATH)
  return request
end

--- Keeps a request that was answered, if somebody watches it. `ctx` is nil, or has no path,
-- when the gateway did not read the request.
function _M.record(ctx)
  if not watches or not ctx or not ctx.path then
    return
  end
  local dict, wanted = ngx.shared.soaig_live, false
  for _, watch in ipairs(watches) do
    if accepts(watch, ctx) then
      wanted = take(dict, watch) or wanted
    end
  end
  if wanted then
    dict:rpush("requests", cjson.encode(describe()))
  end
end

local function take_requests(dict)
  local requests = {}
  -- No more than what is there now: the workers go on adding some.
  for i = 1, dict:llen("requests") do
    requests[i] = dict:lpop("requests")
  end
  return requests
end

local function take_skipped(dict, list)
  local skipped = {}
  for _, watch in ipairs(list) do
    local key = "skipped|" .. watch.id
    local count = dict:get(key)
    if count then
      dict:incr(key, -count)
      skipped[watch.id] = count > 0 and count or nil
    end
  end
  return skipped
end

--- Receives the watches, as a JSON list of:
--   id          name of the watch
--   workspaces  the ones to capture, as the keys of an object. Without it, everything, even
--               the requests without route
--   service, route   optional names
-- Returns what was captured since the last call: the requests, already in JSON, and how
-- many are missing for each watch. Returns nil when the list cannot be read.
function _M.exchange(text)
  local list = cjson.decode(text or "")
  if type(list) ~= "table" then
    return nil
  end
  local dict = ngx.shared.soaig_live
  if not dict:get("watches") then
    -- What nobody came to take is from another time.
    dict:delete("requests")
  end
  dict:set("watches", text, KEEP_WATCHES)
  return take_requests(dict), take_skipped(dict, list)
end

return _M
