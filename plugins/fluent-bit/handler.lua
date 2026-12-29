--- Sends each request and its response, with headers and bodies, to the HTTP
-- input of Fluent Bit.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "fluent-bit", version = "0.3.2", priority = 20 }

-- Fluent Bit refuses more than 4 MB at once by default.
local BATCH_BYTES = 1024 * 1024

local HIDDEN = "[hidden]"
local ALWAYS_HIDDEN = {
  "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key", "x-goog-api-key",
  "access_token", "refresh_token", "id_token", "api_key", "apikey", "token", "client_secret", "password",
}

local PARTS = { "request_headers", "query_parameters", "request_body", "response_headers", "response_body" }

--- The parts to send. A configuration saved before the option existed has every one.
local function chosen_parts(config)
  local parts = {}
  for _, part in ipairs(config.include or PARTS) do
    parts[part] = true
  end
  if config.max_body_bytes == 0 then
    parts.request_body, parts.response_body = nil, nil
  end
  return parts
end

local function hidden_names(extra)
  local names = {}
  for _, list in ipairs({ ALWAYS_HIDDEN, extra }) do
    for _, name in ipairs(list) do
      names[name:lower()] = true
    end
  end
  return names
end

function _M.prepare(config)
  local headers = { ["Content-Type"] = "application/json" }
  for name, value in pairs(config.headers) do
    headers[name] = value
  end
  return {
    parts = chosen_parts(config),
    hidden = hidden_names(config.hide),
    max_body_bytes = config.max_body_bytes,
    queue = soaig.queue.new({
      name = "fluent-bit",
      size = config.batch_size,
      batch_bytes = BATCH_BYTES,
      interval = config.flush_interval,
      send = function(entries)
        return soaig.http.post(config.url, headers, "[" .. table.concat(entries, ",") .. "]")
      end,
    }),
  }
end

--- Keeps the start of the request. The priority is low so that the body of a
-- request that another plugin refuses is never read.
function _M.access(conf)
  if conf.parts.request_body then
    local state = soaig.state("fluent-bit")
    state.request_body, state.request_truncated = soaig.request.body(conf.max_body_bytes)
  end
end

--- Keeps the start of the response while it goes to the client.
function _M.body_filter(conf)
  if not conf.parts.response_body then
    return
  end
  local state = soaig.state("fluent-bit")
  local size = state.size or 0
  if size > conf.max_body_bytes then
    return
  end
  local chunk = soaig.response.chunk()
  if chunk ~= "" then
    state.chunks = state.chunks or {}
    -- One byte too many tells that the body is longer.
    state.chunks[#state.chunks + 1] = chunk:sub(1, conf.max_body_bytes - size + 1)
    state.size = size + #chunk
  end
end

local function response_body(chunks, limit)
  if chunks then
    local body = table.concat(chunks)
    return body:sub(1, limit), #body > limit
  end
end

local function hide(values, hidden)
  local result = {}
  for name, value in pairs(values) do
    result[name] = (hidden[name:lower()] or soaig.request.is_secret(name)) and HIDDEN or value
  end
  return result
end

local function is_utf8(text)
  return ngx.re.find(text, "^", "jou") ~= nil
end

--- Adds a body to a message. JSON only holds text: the rest goes in base64.
local function add_body(message, body, truncated)
  if not body then
    return
  end
  if truncated then
    message.body_truncated = true
    -- The cut may have split the last character.
    body = body:gsub("[\192-\255][\128-\191]*$", "")
  end
  if not is_utf8(body) then
    message.body_encoding = "base64"
    body = ngx.encode_base64(body)
  end
  message.body = body
end

local function request_message(conf, state)
  local parts, message = conf.parts, {}
  message.headers = parts.request_headers and hide(soaig.request.headers(), conf.hidden) or nil
  message.query = parts.query_parameters and hide(soaig.request.queries(), conf.hidden) or nil
  add_body(message, state.request_body, state.request_truncated)
  return message
end

local function response_message(conf, state)
  local message = {}
  message.headers = conf.parts.response_headers and hide(soaig.response.headers(), conf.hidden) or nil
  add_body(message, response_body(state.chunks, conf.max_body_bytes))
  return message
end

function _M.log(conf)
  local entry, state = soaig.request.summary(), soaig.state("fluent-bit")
  entry.request = request_message(conf, state)
  entry.response = response_message(conf, state)
  conf.queue:push(cjson.encode(entry))
end

return _M
