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
  "messages", "input", "include_usage",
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
-- tokens, "free" for one that does not, "models" for their list, "budget" for what
-- token-budget answers, or nil.
local function endpoint(conf)
  local path, method = soaig.request.path(), soaig.request.method()
  if path:find("%", 1, true) then
    -- The provider could read another path than this one.
    return nil
  end
  if method == "POST" then
    return conf.endpoints[path:match("(/[^/]+/[^/]+)$")] or conf.endpoints[path:match("(/[^/]+)$")]
  end
  if method == "GET" and path:find("/token%-budget$") then
    return "budget"
  end
  return method == "GET" and (path:find("/models$") or path:find("/models/[^/]+$")) and "models" or nil
end

--- Places of the fields of a JSON object, or nil and what is wrong. The provider
-- must read what the gateway checked. Servers written in Go, such as Ollama,
-- ignore the case, also of the letters "ſ" and "K" (Kelvin).
local function read_fields(text)
  local fields = json.fields(text)
  if not fields then
    return nil, "The JSON document holds the same field twice."
  end
  for name in pairs(fields) do
    local folded = name:lower():gsub("\197\191", "s"):gsub("\226\132\170", "k")
    if folded ~= name and CHECKED[folded] then
      return nil, "The field " .. folded .. " must be written exactly like this."
    end
  end
  return fields
end

--- Same thing for the document and its options of a stream.
local function check_fields(body, document)
  local fields, err = read_fields(body)
  if fields and type(document.stream_options) == "table" then
    local place = fields.stream_options
    local options
    options, err = read_fields(body:sub(place[1], place[2]))
    return options and fields, err
  end
  return fields, err
end

--- Some providers take 1 or "true" for true.
local function is_on(value)
  return value and value ~= cjson.null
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
  local fields, err = check_fields(body, document)
  if not fields then
    soaig.llm.refuse(400, "bad_request", err)
    return nil
  end
  if is_on(document.background) then
    soaig.llm.refuse(400, "background_not_supported", "The gateway cannot count the tokens of a background call.")
    return nil
  end
  return body, document, fields
end

--- Options of a stream, with the consumption, or nil when they are fine already.
-- OpenAI only gives it when it is asked to.
local function stream_options(conf, operation, document)
  if operation ~= "chat" or not is_on(document.stream) or not conf.stream_usage then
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

--- Returns the call for the other plugins, or nil once it has been refused.
local function open_call(conf, operation)
  local body, document, fields = read_request()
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
  if next(changes) then
    soaig.request.set_body(json.change(body, fields, changes))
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
  local call
  if operation == "models" or operation == "budget" then
    call = { asks_budget = operation == "budget" }
  else
    call = open_call(conf, operation)
  end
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
