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
  local fallbacks = {}
  -- A configuration saved before version 0.5.0 does not have this field.
  for i, provider in ipairs(config.fallbacks or {}) do
    fallbacks[i] = {
      service = provider.service,
      secret = provider.secret,
      models = next(provider.models) and provider.models,
      stream_usage = provider.stream_usage,
    }
  end
  return {
    format = config.format,
    endpoints = ENDPOINTS[config.format],
    secret = config.secret,
    aliases = config.aliases,
    allowed = allowed,
    stream_usage = config.stream_usage,
    fallbacks = fallbacks,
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
local function stream_options(provider, operation, document)
  if operation ~= "chat" or not is_on(document.stream) or not provider.stream_usage then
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

--- Prepares the call and its body for a provider. `received` is what the client sent.
local function adapt(call, received, provider, model)
  local document = call.request
  local options = stream_options(provider, received.operation, document)
  local changes = { model = model ~= document.model and cjson.encode(model) or nil, stream_options = options }
  call.model = model
  -- The client did not ask for the event that holds the consumption.
  call.hide_usage = options ~= nil
  return next(changes) and json.change(received.body, received.fields, changes) or received.body
end

--- Returns the call for the other plugins and what the client sent, or nil once it
-- has been refused.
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
  local call = {
    format = conf.format,
    operation = operation ~= "free" and operation or nil,
    request = document,
    started = ngx.now(),
  }
  local received = { operation = operation, body = body, fields = fields }
  local sent = adapt(call, received, conf, model)
  if sent ~= body then
    soaig.request.set_body(sent)
  end
  return call, received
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

--- Key of a provider. Returns false when the gateway should have one and does not.
local function key_of(provider)
  local secret = provider.secret and soaig.secrets.get(provider.secret)
  if provider.secret and not secret then
    soaig.log.error("llm-proxy: no secret named ", provider.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return false
  end
  return secret
end

--- Model to ask another provider for, or nil when it cannot take the call.
local function replacement_model(call, provider)
  local model = call.model
  if provider.models then
    model = provider.models[call.request.model] or provider.models[model]
  end
  -- The vectors of two models cannot be compared: an index would silently break.
  if call.operation == "embeddings" and model ~= call.model then
    return nil
  end
  return model
end

--- Names the providers to try when this one fails.
local function fall_back(conf, call, received)
  local request = call.request
  -- The conversation is stored at the first provider: another one would not find it.
  if not call.operation or is_on(request.previous_response_id) or is_on(request.conversation) then
    return
  end
  local replacements = {}
  for _, provider in ipairs(conf.fallbacks) do
    local model, secret = replacement_model(call, provider), key_of(provider)
    if model and secret ~= false then
      replacements[#replacements + 1] = {
        service = provider.service,
        change = function()
          soaig.request.set_body(adapt(call, received, provider, model))
          present(conf.format, secret)
        end,
      }
    end
  end
  if #replacements > 0 then
    soaig.request.fall_back(replacements)
  end
end

function _M.access(conf)
  local operation = endpoint(conf)
  if not operation then
    return soaig.llm.refuse(404, "unknown_endpoint", "The gateway does not serve this address of the provider.")
  end
  local secret = key_of(conf)
  if secret == false then
    return soaig.llm.refuse(503, "provider_key_missing", "The gateway has no key for this provider.")
  end
  local call, received
  if operation == "models" or operation == "budget" then
    call = { asks_budget = operation == "budget" }
  else
    call, received = open_call(conf, operation)
  end
  if not call then
    return
  end
  soaig.llm.start(call)
  present(conf.format, secret)
  soaig.request.hide_client()
  -- A compressed answer could not be read.
  soaig.request.clear_header("Accept-Encoding")
  if received then
    fall_back(conf, call, received)
  end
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
