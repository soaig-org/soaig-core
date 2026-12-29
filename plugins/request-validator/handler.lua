--- Refuses the requests that do not respect the OpenAPI document of the API. The document
-- is prepared once, when the configuration is loaded.
local operations = require "plugins.request-validator.operations"
local parameters = require "plugins.request-validator.parameters"
local schemas = require "plugins.request-validator.schema"
local soaig = require "soaig"
local values = require "plugins.request-validator.values"

-- After mcp: the call of a tool is checked as the request that it stands for.
local _M = { name = "request-validator", version = "0.1.0", priority = 840 }

local REQUESTS = "soaig_request_validator_requests_total"
soaig.metrics.define(REQUESTS, "counter", "Requests compared with the OpenAPI document of their API, by finding.")

-- Longest name of a field that an error repeats.
local MAX_NAME = 100

function _M.prepare(config)
  local prepared, left_out = operations.prepare(config.document, config.base_path)
  for _, path in ipairs(left_out) do
    soaig.log.warn("request-validator: the path ", path, " of the document cannot be read: its requests are unknown")
  end
  return {
    operations = prepared,
    blocks = config.mode == "block",
    passes_operations = config.on_unknown_operation == "pass",
    passes_query = config.on_unknown_query == "pass",
    max_body_size = config.max_body_size,
  }
end

-- request -------------------------------------------------------------------

--- Parameters without a value hold true: they are empty texts here.
local function read_queries()
  local queries = soaig.request.queries()
  for name, value in pairs(queries) do
    if value == true then
      queries[name] = ""
    end
    for i, item in ipairs(type(value) == "table" and value or {}) do
      value[i] = item == true and "" or item
    end
  end
  return queries
end

--- Joins the headers that the client repeats, as the service may do.
local function read_headers()
  local headers = {}
  for name, value in pairs(soaig.request.headers()) do
    headers[name] = type(value) == "table" and table.concat(value, name == "cookie" and "; " or ", ") or value
  end
  return headers
end

--- A cookie sent several times holds a list, like a query parameter: the service may read any
-- of its values.
local function read_cookies(text)
  local cookies = {}
  for pair in (text or ""):gmatch("[^;]+") do
    local name, value = pair:match("^([^=]*)=%s*(.*)$")
    name = name and name:gsub("%s+", "")
    local known = name and cookies[name]
    if type(known) == "table" then
      known[#known + 1] = value
    elseif name then
      cookies[name] = known and { known, value } or value
    end
  end
  return cookies
end

-- checks --------------------------------------------------------------------

-- What a request can be blamed for: the status and the code of the refusal.
local REFUSALS = {
  unknown_operation = { 404, "unknown_operation" },
  unknown_method = { 405, "method_not_allowed" },
  parameter = { 400, "invalid_request" },
  body = { 400, "invalid_request" },
  media_type = { 415, "unsupported_media_type" },
  large_body = { 413, "request_too_large" },
  too_complex = { 400, "invalid_request" },
  unchecked = { 500, "request_not_checked" },
}

local function blame(finding, place, message, name)
  return { finding = finding, place = place, message = message, name = name }
end

local function check_parameters(conf, operation, parts, run)
  for _, parameter in ipairs(operation.parameters) do
    local found = parameters.check(parameter, parts, run)
    if found then
      return blame("parameter", found.place, found.message, found.name)
    end
  end
  if not conf.passes_query then
    local name = parameters.unknown_query(operation.parameters, conf.operations.query_keys, parts.query)
    if name then
      return blame("parameter", "query", "has an unknown parameter", name)
    end
  end
end

local function check_json(conf, check, size, run)
  local text = size and size <= conf.max_body_size and soaig.request.body()
  if not text then
    return blame("large_body", "body", "is too large to be checked")
  end
  local document, message = values.decode(text)
  if document == nil then
    return blame("body", "body", message)
  end
  local found = check(document, run)
  return found and blame("body", "body" .. found.place, found.message, found.name)
end

--- Type of the body, or nil when the client gives several: the service may read another one.
local function body_type(content_type)
  local is_repeated = content_type:gsub('"[^"]*"', ""):find(",", 1, true)
  return not is_repeated and operations.media_type(content_type) or nil
end

local function check_body(conf, operation, content_type, run)
  local size = soaig.request.body_size()
  if size == 0 then
    return operation.body.is_required and blame("body", "body", "is required") or nil
  end
  local media_type = body_type(content_type or "")
  local check = media_type and operations.body_check(operation, media_type)
  if not check then
    return blame("media_type", "body", "has a type that this operation does not take")
  end
  if media_type == "application/json" or media_type:find("%+json$") then
    return check_json(conf, check, size, run)
  end
end

--- When a part of the request could not be checked, this is what is wrong with it.
local function explain(wrong, run)
  if run.halted and (wrong or run.halted == "too_complex") then
    return blame(run.halted, wrong and wrong.place or "request", run.reason)
  end
  return wrong
end

--- Compares the request with the document. Returns what is wrong, or nil, then the
-- operation and the methods of the path.
local function inspect(conf)
  local operation, found = operations.find(conf.operations, soaig.request.method(), soaig.request.path())
  if not operation then
    local finding = found and "unknown_method" or "unknown_operation"
    return blame(finding, "request", "is not in the document of the API"), nil, found
  end
  if operation.unreadable then
    return blame("unchecked", "request", operation.unreadable), operation
  end
  local headers, run = read_headers(), schemas.start()
  local parts = { path = found, query = read_queries(), header = headers, cookie = read_cookies(headers.cookie) }
  local wrong = check_parameters(conf, operation, parts, run) or check_body(conf, operation, headers["content-type"], run)
  return explain(wrong, run), operation
end

-- phases --------------------------------------------------------------------

local function count(finding, is_refused)
  local route = soaig.route.get()
  soaig.metrics.inc(REQUESTS, soaig.metrics.labels({
    { "workspace", route.workspace }, { "route", route.name }, { "finding", finding }, { "refused", tostring(is_refused) },
  }))
end

--- Tells the logs what is wrong, never what the client sent.
local function report(wrong, operation)
  soaig.request.annotate("validation", {
    finding = wrong.finding, operation = operation and operation.name, place = wrong.place, message = wrong.message,
  })
  if wrong.finding == "unchecked" then
    soaig.log.error("request-validator: ", operation.name, " cannot be checked: ", wrong.message)
  end
end

local function refuse(wrong, allowed)
  local status, code = unpack(REFUSALS[wrong.finding])
  local headers
  if allowed then
    local methods = {}
    for method in pairs(allowed) do
      methods[#methods + 1] = method
    end
    table.sort(methods)
    headers = { Allow = table.concat(methods, ", ") }
  end
  local message = "The gateway cannot check this request."
  if wrong.finding ~= "unchecked" then
    local name = wrong.name and #wrong.name <= MAX_NAME and ': "' .. wrong.name .. '"' or ""
    message = wrong.place .. " " .. wrong.message .. name .. "."
  end
  return soaig.response.error(status, code, message, headers)
end

function _M.access(conf)
  local wrong, operation, allowed = inspect(conf)
  if not wrong then
    return count("none", false)
  end
  if not operation and conf.passes_operations then
    return count(wrong.finding, false)
  end
  count(wrong.finding, conf.blocks)
  report(wrong, operation)
  if conf.blocks then
    return refuse(wrong, allowed)
  end
end

return _M
