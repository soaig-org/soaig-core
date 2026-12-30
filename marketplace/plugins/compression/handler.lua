--- Compresses the answers on their way to the clients.
local encoders = require "plugins.compression.encoders"
local negotiation = require "plugins.compression.negotiation"
local soaig = require "soaig"

-- After all the others: they read the answer and change it as the service wrote it.
local _M = { name = "compression", version = "0.1.0", priority = 1 }

function _M.init(folder)
  encoders.init(folder)
end

function _M.prepare(config)
  local prepared = {
    encodings = {}, types = {}, min_bytes = config.min_bytes, with_cookies = config.with_cookies,
  }
  for i, name in ipairs(config.encodings) do
    local encoding, err = encoders.prepare(name, config.level)
    if not encoding then
      return nil, err
    end
    prepared.encodings[i] = encoding
  end
  for _, kind in ipairs(config.types) do
    prepared.types[kind] = true
  end
  return prepared
end

-- They describe the exact bytes that the service sent.
local DIGESTS = { "content-digest", "content-md5", "digest" }

--- A repeated header as one text.
local function text_of(value)
  return type(value) == "table" and table.concat(value, ", ") or value or ""
end

local function has_type(conf, headers)
  local kind = text_of(headers["content-type"]):match("^[^;%s]*"):lower()
  return conf.types[kind] or conf.types[kind:match("%+[^+]*$")]
end

--- True for an answer that can be compressed, whoever asks for it. The errors are short, and
-- 206 is a part of an answer.
local function is_compressible(conf, headers)
  local status = soaig.response.status()
  if status < 200 or status > 203 or headers["content-encoding"] or not has_type(conf, headers) then
    return false
  end
  local length = tonumber(headers["content-length"])
  if length and length < conf.min_bytes or text_of(headers["cache-control"]):lower():find("no-transform", 1, true) then
    return false
  end
  for _, name in ipairs(DIGESTS) do
    if headers[name] then
      return false
    end
  end
  return true
end

--- True when another site can make the browser send this request with the rights of its
-- user, then watch the size of the answer: the start of the attack BREACH.
local function has_ambient_rights()
  local authorization = soaig.request.client_header("Authorization") or ""
  return soaig.request.client_header("Cookie") ~= nil or authorization:lower():find("^basic ") ~= nil
end

--- Tells the caches that the answer depends on what the client accepts.
local function vary(headers)
  local names = text_of(headers.vary):lower()
  if names ~= "*" and not names:find("accept-encoding", 1, true) then
    soaig.response.add_header("Vary", "Accept-Encoding")
  end
end

--- Describes the compressed answer. Its ETag becomes weak: the bytes are not the ones that
-- the service named, but the content is the same.
local function describe(encoding, headers)
  soaig.response.set_header("Content-Encoding", encoding.name)
  soaig.response.set_header("Content-Length", nil)
  soaig.response.set_header("Accept-Ranges", nil)
  local etag = headers.etag
  if etag and etag:sub(1, 2) ~= "W/" then
    soaig.response.set_header("ETag", "W/" .. etag)
  end
end

function _M.header_filter(conf)
  local headers = soaig.response.headers()
  if not is_compressible(conf, headers) then
    return
  end
  vary(headers)
  if soaig.request.method() == "HEAD" or not conf.with_cookies and has_ambient_rights() then
    return
  end
  local encoding = negotiation.choose(soaig.request.client_header("Accept-Encoding"), conf.encodings)
  local encoder = encoding and encoders.open(encoding)
  if not encoder then
    return
  end
  local state = soaig.state("compression")
  state.encoder = encoder
  -- Without a length, the service may be writing the answer little by little: each part
  -- goes to the client at once.
  state.after = headers["content-length"] and encoders.PART or encoders.FLUSH
  describe(encoding, headers)
end

function _M.body_filter()
  local state = soaig.state("compression")
  if not state.encoder then
    return
  end
  local text, last = soaig.response.chunk() or "", soaig.response.last_chunk()
  if state.failed or text == "" and not last then
    return soaig.response.set_chunk(nil)
  end
  local compressed = state.encoder:write(text, last and encoders.LAST or state.after)
  -- The client already knows the encoding: it must find the end missing, not a plain text.
  state.failed = not compressed
  soaig.response.set_chunk(compressed)
  if state.failed then
    soaig.log.error("compression: the library failed, the answer is cut")
  end
end

--- Also for the answers that stopped before their end.
function _M.log()
  local encoder = soaig.state("compression").encoder
  if encoder then
    encoder:close()
  end
end

return _M
