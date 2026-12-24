--- Records a span for each request and passes the trace on to the upstream, with
-- the traceparent header of W3C Trace Context.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "opentelemetry", version = "0.3.0", priority = 2100 }

local SERVER, ERROR = 2, 2

local function attribute(name, value)
  if type(value) == "table" then
    return { key = name, value = value }
  end
  if type(value) == "number" then
    -- OTLP writes 64-bit integers as strings.
    value = value % 1 == 0 and { intValue = tostring(value) } or { doubleValue = value }
  else
    value = { stringValue = value }
  end
  return { key = name, value = value }
end

--- A duration stays a decimal number when it is 0: a store of traces gives each
-- attribute a single type.
local function duration(seconds)
  return seconds and { doubleValue = seconds }
end

function _M.prepare(config)
  local headers = { ["Content-Type"] = "application/json" }
  for name, value in pairs(config.headers) do
    headers[name] = value
  end
  local resource = { attributes = { attribute("service.name", config.service_name) } }
  local scope = { name = "soaig", version = soaig.version }
  return {
    ratio = config.sampling_ratio,
    queue = soaig.queue.new({
      name = "opentelemetry",
      size = config.batch_size,
      interval = config.flush_interval,
      send = function(spans)
        return soaig.http.post(config.endpoint, headers, cjson.encode({
          resourceSpans = { { resource = resource, scopeSpans = { { scope = scope, spans = spans } } } },
        }))
      end,
    }),
  }
end

local ZEROS = "^0+$"

--- Reads "version-trace-parent-flags", or returns nothing when it is not valid.
local function parse(header)
  local version, trace, parent, flags = (header or ""):match("^(%x%x)%-(%x+)%-(%x+)%-(%x%x)")
  if version and version ~= "ff" and #trace == 32 and #parent == 16
    and not header:find("%u") and not trace:find(ZEROS) and not parent:find(ZEROS) then
    return trace, parent, tonumber(flags, 16) % 2 == 1
  end
end

local function start(conf)
  local span = soaig.state("opentelemetry")
  span.trace, span.parent, span.sampled = parse(soaig.request.header("traceparent"))
  if not span.trace then
    span.trace, span.sampled = soaig.crypto.random_hex(16), math.random() < conf.ratio
  end
  span.id = soaig.crypto.random_hex(8)
  return span
end

function _M.access(conf)
  local span = start(conf)
  soaig.request.set_header("traceparent", "00-" .. span.trace .. "-" .. span.id .. "-" .. (span.sampled and "01" or "00"))
end

local function nanoseconds(seconds)
  return string.format("%.0f000000", seconds * 1000)
end

--- Attributes of a call to a model, under the names of the GenAI conventions of
-- OpenTelemetry. The messages are never part of them.
local function model_attributes(llm)
  if not llm then
    return {}
  end
  return {
    { "gen_ai.operation.name", llm.operation == "embeddings" and "embeddings" or "chat" },
    { "gen_ai.provider.name", llm.format },
    { "gen_ai.request.model", llm.model },
    { "gen_ai.response.time_to_first_chunk", duration(llm.first_chunk) },
    { "gen_ai.usage.input_tokens", llm.input_tokens },
    { "gen_ai.usage.cache_read.input_tokens", llm.cached_input_tokens },
    { "gen_ai.usage.cache_creation.input_tokens", llm.cache_write_tokens },
    { "gen_ai.usage.output_tokens", llm.output_tokens },
  }
end

local function add(attributes, pairs_list)
  for _, pair in ipairs(pairs_list) do
    if pair[2] ~= nil then
      attributes[#attributes + 1] = attribute(pair[1], pair[2])
    end
  end
end

function _M.log(conf)
  local span = soaig.state("opentelemetry")
  if not span.id then
    -- No route matched: the access phase did not run.
    span = start(conf)
  end
  if not span.sampled then
    return
  end

  local request = soaig.request.summary()
  local attributes = {}
  add(attributes, {
    { "http.request.method", request.method },
    { "http.response.status_code", request.status },
    { "server.address", request.host },
    { "url.path", request.path },
    { "client.address", request.client },
    { "soaig.request_id", request.request_id },
    { "soaig.workspace", request.workspace },
    { "soaig.service", request.service },
    { "soaig.route", request.route },
    { "soaig.consumer", request.consumer },
    { "soaig.upstream.address", request.upstream },
    { "soaig.upstream.duration", duration(request.upstream_duration) },
  })
  add(attributes, model_attributes(request.llm))
  conf.queue:push({
    traceId = span.trace,
    spanId = span.id,
    parentSpanId = span.parent,
    name = request.method .. (request.route and " " .. request.route or ""),
    kind = SERVER,
    startTimeUnixNano = nanoseconds(request.started_at),
    endTimeUnixNano = nanoseconds(request.started_at + request.duration),
    attributes = attributes,
    status = request.status >= 500 and { code = ERROR } or nil,
  })
end

return _M
