--- Passes requests on to an LLM provider with the key of the gateway, chooses the
-- model and reads how many tokens each call consumed. The format of the provider
-- stays the same: only the address and the key change for the client.
local cjson = require "cjson.safe"
local json = require "plugins.llm-proxy.json"
local providers = require "plugins.llm-proxy.providers"
local soaig = require "soaig"
local usage = require "plugins.llm-proxy.usage"

local _M = { name = "llm-proxy", version = "0.2.4", priority = 780 }

-- What clients may call, by the end of the path. The others could consume tokens
-- that nobody counts, such as batches, or show the files of other clients.
local ENDPOINTS = {
  openai = {
    ["/chat/completions"] = "chat",
    ["/responses"] = "responses",
    ["/responses/compact"] = "responses",
    ["/responses/input_tokens"] = "responses",
    ["/embeddings"] = "embeddings",
  },
  anthropic = {
    ["/messages"] = "messages",
    ["/messages/count_tokens"] = "messages",
  },
}

-- The ones that consume no token.
local FREE = { ["/responses/input_tokens"] = true, ["/messages/count_tokens"] = true }

local REFUSALS = {
  unknown_endpoint = { 404, "unknown_endpoint", "The gateway does not serve this address of the provider." },
  model_not_allowed = { 403, "model_not_allowed", "This model is not allowed here." },
  provider_key_missing = { 503, "provider_key_missing", "The gateway has no key for this provider." },
  service_disabled = { 503, "service_disabled", "This service is turned off." },
}

-- What identifies the client at the gateway is not for the provider.
local CREDENTIALS = { "Authorization", "X-API-Key", "API-Key", "Cookie" }

-- Fields that decide what a call may do and how many tokens it consumes.
local CHECKED = {}
for _, name in ipairs({
  "model", "stream", "stream_options", "background", "max_tokens", "max_completion_tokens", "max_output_tokens",
  "messages", "input", "include_usage",
}) do
  CHECKED[name] = true
end

function _M.prepare(config)
  local list = providers.prepare(config)
  return {
    -- Nil on the paths of the plugin, where the call tells the format.
    format = config.format,
    providers = list,
    models = config.providers and providers.models(list),
  }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  local names = {}
  for _, provider in ipairs(conf.providers) do
    names[#names + 1] = provider.secret
  end
  return names
end

local function refuse(reason)
  return soaig.llm.refuse(unpack(REFUSALS[reason]))
end

--- Finds a call among the ones of a format, or of any of them.
local function find_operation(format, path)
  for name, operations in pairs(ENDPOINTS) do
    if operations[path] and (not format or format == name) then
      return { name = operations[path], format = name, free = FREE[path] }
    end
  end
end

--- What a GET asks for.
local function read_operation(format, path)
  if path:find("/token%-budget$") then
    return { name = "budget", format = format or "openai" }
  elseif path:find("/models$") or path:find("/models/[^/]+$") then
    -- Only the clients of Anthropic send this header.
    return { name = "models", format = format or soaig.request.header("anthropic-version") and "anthropic" or "openai" }
  end
end

--- What a request wants, or nil: `name` is "chat", "responses", "messages" or
-- "embeddings" for a call to a model, "models" for their list, "budget" for what
-- token-budget answers.
local function operation_of(conf)
  local path, method = soaig.request.path(), soaig.request.method()
  if path:find("%", 1, true) then
    -- The provider could read another path than this one.
    return nil
  elseif method == "GET" then
    return read_operation(conf.format, path)
  elseif method ~= "POST" then
    return nil
  elseif not conf.format then
    return find_operation(nil, soaig.request.route_path())
  end
  return find_operation(conf.format, path:match("(/[^/]+/[^/]+)$")) or find_operation(conf.format, path:match("(/[^/]+)$"))
end

--- Lists the models that clients may ask for, in a document that the clients of
-- OpenAI and of Anthropic both read.
local function list_models(names)
  local data = {}
  for i, name in ipairs(names) do
    data[i] = { id = name, object = "model", type = "model", display_name = name, created = 0, owned_by = "soaig" }
  end
  return soaig.response.exit(200, { object = "list", data = data, has_more = false })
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

--- Reads the document sent by the client, as { body, document, fields }. Returns nil
-- once it has been refused.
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
  return { body = body, document = document, fields = fields }
end

--- Options of a stream, with the consumption, or nil when they are fine already.
-- OpenAI only gives it when it is asked to.
local function stream_options(taker, operation, document)
  if operation ~= "chat" or not is_on(document.stream) or not taker.stream_usage then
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

--- Puts the credentials of a provider in place of the ones of the client.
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

--- Prepares the call for a provider. Returns the body to send, which is the one of
-- the client when nothing has to change.
local function adapt(call, received, taker)
  local document = received.document
  local options = stream_options(taker, call.operation, document)
  local changes = {
    model = taker.model ~= document.model and cjson.encode(taker.model) or nil,
    stream_options = options,
  }
  call.model = taker.model
  -- The client did not ask for the event that holds the consumption.
  call.hide_usage = options ~= nil
  return next(changes) and json.change(received.body, received.fields, changes) or received.body
end

--- Sends the request to the first provider that is not turned off, and removes the
-- ones before it. Returns nil when they all are.
local function choose(takers)
  while takers[1] and takers[1].service and not soaig.request.set_service(takers[1].service) do
    table.remove(takers, 1)
  end
  return takers[1]
end

--- Names the providers to try when the first one fails.
local function fall_back(call, received, takers)
  local document = received.document
  -- The conversation is stored at the first provider: another one would not find it.
  if #takers < 2 or is_on(document.previous_response_id) or is_on(document.conversation) then
    return
  end
  local replacements = {}
  for i = 2, #takers do
    local taker = takers[i]
    replacements[i - 1] = {
      service = taker.service,
      change = function()
        soaig.request.set_body(adapt(call, received, taker))
        present(call.format, taker.secret)
      end,
    }
  end
  soaig.request.fall_back(replacements)
end

--- Starts a call to a model, as the other plugins see it.
local function open_call(operation, received, taker)
  local call = {
    format = operation.format,
    operation = not operation.free and operation.name or nil,
    request = received.document,
    started = ngx.now(),
  }
  local sent = adapt(call, received, taker)
  if sent ~= received.body then
    soaig.request.set_body(sent)
  end
  return call
end

--- What the providers must serve to take the request, if anything.
local function wanted(operation)
  if operation.name == "models" then
    return operation.format == "anthropic" and "messages" or "chat"
  end
  return operation.name ~= "budget" and operation.name or nil
end

--- Providers for the request, the first one being ready to receive it, or nil once
-- it has been refused.
local function find_takers(conf, operation, received)
  local takers, reason = providers.takers(conf.providers, wanted(operation), received and received.document.model)
  if takers and choose(takers) then
    return takers
  end
  refuse(takers and "service_disabled" or reason)
end

--- Sends the call to the first provider that can take it.
local function forward(conf, operation, received)
  local takers = find_takers(conf, operation, received)
  if not takers then
    return
  end
  local call = received and open_call(operation, received, takers[1]) or { asks_budget = operation.name == "budget" }
  soaig.llm.start(call)
  present(operation.format, takers[1].secret)
  soaig.request.hide_client()
  -- A compressed answer could not be read.
  soaig.request.clear_header("Accept-Encoding")
  if call.operation then
    fall_back(call, received, takers)
  end
end

function _M.access(conf)
  if not conf.format then
    -- The SDK of Anthropic adds /v1 to the address, the one of OpenAI does not. The
    -- services already have it.
    soaig.request.set_path((soaig.request.route_path():gsub("^/v1/", "/")))
  end
  local operation = operation_of(conf)
  if not operation then
    return refuse("unknown_endpoint")
  elseif operation.name == "budget" then
    return forward(conf, operation)
  elseif operation.name ~= "models" then
    local received = read_request()
    return received and forward(conf, operation, received)
  elseif conf.models then
    return list_models(conf.models)
  end
  return forward(conf, operation)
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
