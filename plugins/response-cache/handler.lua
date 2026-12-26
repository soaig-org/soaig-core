--- Gives again the answers that a service already gave, for a while.
local freshness = require "plugins.response-cache.freshness"
local soaig = require "soaig"
local store = require "plugins.response-cache.store"

-- After everything that may refuse, count or change the request. Before upstream-auth,
-- which replaces the credentials that tell the clients apart.
local _M = { name = "response-cache", version = "0.2.0", priority = 745 }

local REQUESTS = "soaig_cache_requests_total"
soaig.metrics.define(REQUESTS, "counter", "Requests that the cache could answer, by result.")

local CHANGES = { POST = true, PUT = true, PATCH = true, DELETE = true }

--- What tells the clients apart, as a list. A missing value is false: nil would end it.
local function client_of(conf)
  local headers = soaig.request.headers()
  local client = {}
  local function add(value)
    client[#client + 1] = value or false
  end
  if conf.per_client then
    local consumer = soaig.consumer.get() or {}
    add(consumer.id)
    -- The service receives them, and an administrator may change them.
    add(consumer.groups)
    add(headers.authorization)
    -- The plugin that accepted it may have removed it from the headers.
    add(soaig.credentials.proof())
    add(headers.cookie)
  end
  for _, name in ipairs(conf.vary_headers) do
    add(headers[name:lower()])
  end
  return client
end

--- True for a request that another one may have answered. Some services read the body
-- of a GET, which the cache does not compare, and a WebSocket starts with a GET.
local function is_plain_read(method)
  return method == "GET" and not soaig.request.header("upgrade") and soaig.request.body_size() == 0
end

function _M.access(conf)
  local method = soaig.request.method()
  local reads = is_plain_read(method)
  if not reads and not CHANGES[method] then
    return
  end
  local state = soaig.state("response-cache")
  local entry = store.open(conf._id .. ":" .. conf.generation, client_of(conf))
  local answer = reads and store.find(entry)
  if answer then
    state.result = "hit"
    return soaig.response.replay(answer.status, answer.headers, answer.body)
  end
  state.result = reads and "miss" or nil
  state.entry = entry
  store.watch(entry)
end

--- Tells the client what the cache did, in the words of RFC 9211.
local function describe(status)
  soaig.response.add_header("Cache-Status", "Soaig; " .. status)
end

function _M.header_filter(conf)
  local state = soaig.state("response-cache")
  if state.result == "hit" then
    return describe("hit")
  end
  local answer = state.entry and state.entry.answer
  if not answer then
    return
  end
  if not state.result then
    -- The service accepted a change: what it answered before may be wrong.
    if answer.status < 400 then
      store.forget(state.entry)
    end
    return
  end
  local seconds = freshness.seconds(answer, conf.ttl, conf.force_ttl)
  local kept = seconds > 0 and store.keep(state.entry, seconds, conf.max_bytes)
  describe(kept and "fwd=miss; stored" or "fwd=miss")
end

function _M.log()
  local result = soaig.state("response-cache").result
  if not result then
    return
  end
  soaig.request.annotate("cache", result)
  local route = soaig.route.get()
  soaig.metrics.inc(REQUESTS, soaig.metrics.labels({
    { "workspace", route.workspace }, { "route", route.name }, { "result", result },
  }))
end

return _M
