--- Answers of the services, kept in memory for the next requests. An answer is noted
-- as the service gave it, before the plugins change it, and takes the place of the
-- service when it is served: the same plugins then change it again.
local cjson = require "cjson.safe"
local soaig = require "soaig"
local resty_sha256 = require "resty.sha256"

local concat = table.concat
local floor = math.floor

local _M = {}

-- Also how long the gateway remembers that the answers of an address are outdated.
local MAX_SECONDS = 86400

local PREFIX = "response-cache:"
local OUTDATED = "response-cache-outdated:"

-- They belong to one connection, or nginx writes them for each answer.
local NOT_KEPT = {
  "connection", "keep-alive", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade",
  "content-length", "date", "server",
}

local function digest(value)
  local sha = resty_sha256:new()
  sha:update(cjson.encode(value))
  return sha:final()
end

--- Prepares the current request for the cache. `scope` separates what must never mix,
-- `client` is any value that tells the clients apart, and `filter_query` removes from a
-- query what does not change the answer.
function _M.open(scope, client, filter_query)
  local var = ngx.var
  -- The scheme and the host as the client wrote them: the service receives both, and
  -- may repeat them in a link or a redirection.
  local address = digest({
    scope, soaig.route.get().id, soaig.service.get().id, var.soaig_client_scheme or "", var.http_host or "",
    soaig.request.path(), filter_query(var.args or ""),
  })
  return {
    address = address,
    key = PREFIX .. address .. digest({ client }),
    -- As they are now: later plugins change what the service receives.
    request_headers = soaig.request.headers(),
    asked_at = ngx.now(),
  }
end

--- Names of the headers that the answer depends on, from its header Vary. Returns nil
-- when the gateway cannot tell which requests may receive the same answer.
local function varying(headers)
  local value = headers.vary or ""
  if type(value) == "table" then
    value = concat(value, ",")
  end
  local names = {}
  for name in value:lower():gmatch("[^%s,]+") do
    -- The gateway writes these itself, whatever the client sent.
    if name == "*" or name == "x-real-ip" or name:find("^x%-consumer%-") or name:find("^x%-forwarded%-") then
      return nil
    end
    names[#names + 1] = name
  end
  table.sort(names)
  return names
end

local function variant(entry, names)
  local values = {}
  for i, name in ipairs(names) do
    values[i] = { name, entry.request_headers[name] or false }
  end
  return entry.key .. digest(values)
end

--- An answer is one line of JSON that describes it, then its body.
local function read(key)
  local value = soaig.cache.get(key)
  if not value then
    return nil
  end
  local line_end = value:find("\n", 1, true)
  local answer = cjson.decode(value:sub(1, line_end - 1))
  answer.body = value:sub(line_end + 1)
  return answer
end

--- Finds the answer kept for this request: { status, headers, body }, or nil.
function _M.find(entry)
  local answer = read(entry.key)
  if answer and answer.vary then
    answer = read(variant(entry, answer.vary))
  end
  if not answer or answer.asked_at <= (soaig.cache.get(OUTDATED .. entry.address) or 0) then
    return nil
  end
  answer.headers.age = (tonumber(answer.headers.age) or 0) + floor(ngx.now() - answer.asked_at)
  return answer
end

--- Keeps the noted answer for that long, unless its body is larger than `max_bytes`.
-- Returns whether it can be kept.
function _M.keep(entry, seconds, max_bytes)
  local headers = entry.answer.headers
  local length = tonumber(headers["content-length"])
  local names = varying(headers)
  if not names or (length and length > max_bytes) then
    return false
  end
  entry.seconds, entry.max_bytes, entry.length, entry.names = math.min(seconds, MAX_SECONDS), max_bytes, length, names
  entry.chunks, entry.size = {}, 0
  return true
end

local function store(entry)
  -- The time spent on the way counts.
  local ttl = entry.seconds - (ngx.now() - entry.asked_at)
  -- A connection that broke may look like the end of the answer.
  if ttl <= 0 or (entry.length and entry.length ~= entry.size) then
    return
  end
  local answer = entry.answer
  for _, name in ipairs(NOT_KEPT) do
    answer.headers[name] = nil
  end
  answer.asked_at = entry.asked_at
  local key = entry.key
  if #entry.names > 0 then
    soaig.cache.set(key, cjson.encode({ vary = entry.names }) .. "\n", ttl)
    key = variant(entry, entry.names)
  end
  -- An answer that does not fit in the memory is not kept: it is not worth an error.
  soaig.cache.set(key, cjson.encode(answer) .. "\n" .. concat(entry.chunks), ttl)
end

--- Collects a part of the body, once the answer can be kept.
local function collect(entry, chunk, last)
  local chunks = entry.chunks
  if not chunks then
    return
  end
  entry.size = entry.size + #chunk
  if entry.size > entry.max_bytes then
    entry.chunks = nil
    return
  end
  chunks[#chunks + 1] = chunk
  if last then
    store(entry)
    entry.chunks = nil
  end
end

--- Notes in `entry.answer` what the service gives, before the plugins change it.
function _M.watch(entry)
  soaig.response.observe({
    head = function(status, headers) entry.answer = { status = status, headers = headers } end,
    chunk = function(chunk, last) collect(entry, chunk, last) end,
  })
end

--- Forgets the answers of this address, for every client. The ones that the service is
-- preparing now are outdated too.
function _M.forget(entry)
  soaig.cache.set(OUTDATED .. entry.address, ngx.now(), MAX_SECONDS)
end

return _M
