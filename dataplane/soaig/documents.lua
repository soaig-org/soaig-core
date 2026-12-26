--- JSON documents that other servers publish, such as their public keys. Each worker
-- keeps them in memory and reads them again from time to time.
local cjson = require "cjson.safe"
local http = require "soaig.http"
local shared = require "soaig.shared"

local _M = {}

local TTL = 600
local FAILURE_TTL = 5
-- What is missing may be new, or be asked for to flood the server.
local MIN_REFRESH_SECONDS = 30
local TIMEOUT_MS = 5000

local function fetch(document, uri, read)
  local response, err = http.request(uri, { timeout = TIMEOUT_MS })
  local value
  if response and response.status == 200 then
    local content = cjson.decode(response.body)
    if type(content) == "table" then
      value, err = read(content)
    else
      err = "not a JSON document"
    end
  elseif response then
    err = "status " .. response.status
  end
  local now = ngx.now()
  document.fetched = now
  if value then
    document.value, document.expires = value, now + TTL
  else
    -- A known document stays in use while the server cannot be reached.
    document.expires = now + FAILURE_TTL
    ngx.log(ngx.ERR, "cannot read ", uri, ": ", err)
  end
end

--- Reads the document again. Concurrent requests wait for the same answer.
local function refresh(document, uri, read)
  shared.run(document, fetch, document, uri, read)
end

--- The same, while the requests go on with what is known: a server that does not answer
-- must not hold them. Not after a long time without a request: the server may have taken
-- a key away.
local function refresh_later(document, uri, read)
  if ngx.now() >= document.expires + TTL then
    return refresh(document, uri, read)
  end
  document.expires = ngx.now() + FAILURE_TTL + TIMEOUT_MS / 1000
  local ok, err = ngx.timer.at(0, function(premature)
    if not premature then
      refresh(document, uri, read)
    end
  end)
  if not ok then
    ngx.log(ngx.ERR, "cannot read ", uri, ": ", err)
  end
end

--- A collection of documents of the same kind. `read(content)` returns what is worth
-- keeping of a decoded document, or nil and a message. The result has two functions:
--   get(uri)     what `read` returned, or nil when the document was never read
--   renew(uri)   the same, once the document has been read again, unless it was just read
function _M.new(read)
  local documents = {}
  local collection = {}

  function collection.get(uri)
    local document = documents[uri]
    if not document then
      document = { expires = 0, fetched = 0 }
      documents[uri] = document
    end
    if ngx.now() >= document.expires then
      local update = document.value and refresh_later or refresh
      update(document, uri, read)
    end
    return document.value
  end

  function collection.renew(uri)
    local value = collection.get(uri)
    local document = documents[uri]
    if ngx.now() - document.fetched < MIN_REFRESH_SECONDS then
      return value
    end
    refresh(document, uri, read)
    return document.value
  end

  return collection
end

return _M
