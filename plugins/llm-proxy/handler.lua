--- Passes requests on to an LLM provider with the key of the gateway, chooses the
-- model and reads how many tokens each call consumed. The format of the provider
-- stays the same: only the address and the key change for the client.
local cjson = require "cjson.safe"
local json = require "plugins.llm-proxy.json"
local soaig = require "soaig"
local usage = require "plugins.llm-proxy.usage"

local _M = { name = "llm-proxy", version = "0.1.0", priority = 780 }

-- What clients may call, by the end of the path. The others could consume tokens
-- that nobody counts, such as batches, or show the files of other clients.
local ENDPOINTS = {
  openai = {
    ["/chat/completions"] = "chat",
    ["/responses"] = "responses",
    ["/responses/compact"] = "responses",
    ["/responses/input_tokens"] = "free",
    ["/embeddings"] = "embeddings",
  },
  anthropic = {
    ["/messages"] = "messages",
    ["/messages/count_tokens"] = "free",
  },
}

local CREDENTIALS = { "Authorization", "X-API-Key", "API-Key" }

-- Fields that decide what a call may do and how many tokens it consumes.
local CHECKED = {}
for _, name in ipairs({
  "model", "stream", "stream_options", "background", "max_tokens", "max_completion_tokens", "max_output_tokens",
  "messages", "input",
}) do
  CHECKED[name] = true
end

function _M.prepare(config)
  local allowed
  for _, model in ipairs(config.models) do
    allowed = allowed or {}
    allowed[model] = true
  end
  return {
    format = config.format,
    endpoints = ENDPOINTS[config.format],
    secret = config.secret,
    aliases = config.aliases,
    allowed = allowed,
    stream_usage = config.stream_usage,
  }
end

--- "chat", "responses", "messages" or "embeddings" for a call that consumes
-- tokens, "free" for one that does not, "models" for their list, or nil.
local function endpoint(conf)
  local path, method = soaig.request.path(), soaig.request.method()
  if path:find("%", 1, true) then
    -- The provider could read another path than this one.
    return nil
  end
  if method == "POST" then
    return conf.endpoints[path:match("(/[^/]+/[^/]+)$")] or conf.endpoints[path:match("(/[^/]+)$")]
  end
  return method == "GET" and (path:find("/models$") or path:find("/models/[^/]+$")) and "models" or nil
end

--- A checked field under another spelling, such as `Model`, or nil. Servers written
-- in Go, such as Ollama, ignore the case, also of the letters "ſ" and "K" (Kelvin).
local function misspelled(document)
  for name in pairs(document) do
    local folded = name:lower():gsub("\197\191", "s"):gsub("\226\132\170", "k")
    if folded ~= name and CHECKED[folded] then
      return folded
    end
  end
end

--- Reads the document sent by the client. Returns nil once it has been refused.
local function read_request()
  local size = soaig.request.body_size()
  local body = soaig.request.body()
  if not body and size ~= 0 then
    soaig.llm.refuse(413, "request_too_large", "The request body is too large.")
    return nil
  end
  local document = cjson.decode(body or "")
  if type(document) ~= "table" or type(document.model) ~= "string" then
    soaig.llm.refuse(400, "bad_request", "The body must be a JSON document, not compressed, with a model.")
    return nil
  end
  local field = misspelled(document)
  if field then
    soaig.llm.refuse(400, "bad_request", "The field " .. field .. " must be written exactly like this.")
    return nil
  end
  if document.background == true then
    soaig.llm.refuse(400, "background_not_supported", "The gateway cannot count the tokens of a background call.")
    return nil
  end
  return body, document
end

--- Options of a stream, with the consumption, or nil when they are fine already.
-- OpenAI only gives it when it is asked to.
local function stream_options(conf, operation, document)
  if operation ~= "chat" or document.stream ~= true or not conf.stream_usage then
    return nil
  end
  local options = type(document.stream_options) == "table" and document.stream_options or {}
  if options.include_usage == true then
    return nil
  end
  local changed = { include_usage = true }
  for name, value in pairs(options) do
    changed[name] = changed[name] or value
  end
  return cjson.encode(changed)
end

--- Writes the model and the options that differ from the ones of the client.
-- Returns false once the request has been refused.
local function write_request(conf, body, changes)
  if not (conf.allowed or next(changes)) then
    return true
  end
  local fields = json.fields(body)
  if not fields then
    soaig.llm.refuse(400, "bad_request", "The JSON document holds the same field twice.")
    return false
  end
  if next(changes) then
    soaig.request.set_body(json.change(body, fields, changes))
  end
  return true
end

--- Returns the call for the other plugins, or nil once it has been refused.
local function open_call(conf, operation)
  local body, document = read_request()
  if not document then
    return nil
  end
  local model = conf.aliases[document.model] or document.model
  if conf.allowed and not conf.allowed[model] then
    soaig.llm.refuse(403, "model_not_allowed", "This model is not allowed here.")
    return nil
  end
  local options = stream_options(conf, operation, document)
  local changes = { model = model ~= document.model and cjson.encode(model) or nil, stream_options = options }
  if not write_request(conf, body, changes) then
    return nil
  end
  return {
    format = conf.format,
    operation = operation ~= "free" and operation or nil,
    model = model,
    request = document,
    -- The client did not ask for the event that holds the consumption.
    hide_usage = options ~= nil,
    started = ngx.now(),
  }
end

local function present(format, secret)
  for _, name in ipairs(CREDENTIALS) do
    soaig.request.clear_header(name)
  end
  if not secret then
    return
  end
  if format == "anthropic" then
    soaig.request.set_header("X-API-Key", secret)
  else
    soaig.request.set_header("Authorization", "Bearer " .. secret)
  end
end

function _M.access(conf)
  local operation = endpoint(conf)
  if not operation then
    return soaig.llm.refuse(404, "unknown_endpoint", "The gateway does not serve this address of the provider.")
  end
  local secret = conf.secret and soaig.secrets.get(conf.secret)
  if conf.secret and not secret then
    soaig.log.error("llm-proxy: no secret named ", conf.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return soaig.llm.refuse(503, "provider_key_missing", "The gateway has no key for this provider.")
  end
  local call = operation == "models" and {} or open_call(conf, operation)
  if not call then
    return
  end
  soaig.llm.start(call)
  present(conf.format, secret)
  soaig.request.hide_client()
  -- A compressed answer could not be read.
  soaig.request.clear_header("Accept-Encoding")
end

--- The call, when this plugin has to read its answer.
local function counted()
  local call = soaig.llm.call()
  return call and call.operation and call or nil
end

function _M.header_filter()
  local call = counted()
  if call then
    usage.start(call)
    if call.streamed and call.hide_usage then
      soaig.response.set_header("Content-Length", nil)
    end
  end
end

function _M.body_filter()
  local call = counted()
  if call then
    usage.read(call)
  end
end

return _M
