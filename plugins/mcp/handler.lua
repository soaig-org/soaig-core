--- Offers the operations of an API as MCP tools (Model Context Protocol).
-- A call becomes the REST request that it stands for, on the same route: the
-- access rules, the quotas, the timeouts and the balancer apply to it as they do
-- to any client. The answer of the service comes back as the result of the tool.
--
-- Two generations of the protocol share the endpoint. Since 2026-07-28, every
-- request describes itself. The older ones begin with "initialize". Neither
-- needs a session here, so that any gateway can answer any request.
local soaig = require "soaig"
local tools = require "plugins.mcp.tools"
local views = require "plugins.mcp.views"

local _M = { name = "mcp", version = "0.1.1", priority = 850 }

local is_object, json = tools.is_object, tools.json

local MODERN = "2026-07-28"
local LEGACY = "2025-11-25"
local VERSIONS = { MODERN, LEGACY, "2025-06-18" }
local IS_LEGACY = { [LEGACY] = true, ["2025-06-18"] = true }

local META = "io.modelcontextprotocol/"
local MAX_MESSAGE_BYTES = 1048576
-- How long a client may keep the list of the tools.
local LIST_TTL_MS = 60000

local PARSE_ERROR, INVALID_REQUEST, METHOD_NOT_FOUND, INVALID_PARAMS = -32700, -32600, -32601, -32602
local HEADER_MISMATCH, UNSUPPORTED_VERSION = -32020, -32022

local CALLS = "soaig_mcp_tool_calls_total"
soaig.metrics.define(CALLS, "counter", "Calls of MCP tools, by result.")

-- configuration -------------------------------------------------------------

function _M.prepare(config)
  local origins = {}
  for _, origin in ipairs(config.allowed_origins) do
    origins[origin:lower()] = true
  end
  local list, by_name, has_views = {}, {}, false
  for _, tool in ipairs(config.tools) do
    if tool.enabled and not by_name[tool.name] then
      local prepared = tools.prepare(tool, config.base_path)
      list[#list + 1] = prepared
      by_name[tool.name] = prepared
      has_views = has_views or tool.view ~= nil
    end
  end
  return {
    path = config.path,
    instructions = config.instructions,
    origins = origins,
    max_response_size = config.max_response_size,
    tools = list,
    by_name = by_name,
    has_views = has_views,
  }
end

-- messages ------------------------------------------------------------------

--- Ends the request. Returns nothing, so that "return send(...)" is a refusal for
-- the functions that return what they checked.
local function send(status, message)
  soaig.response.exit(status, message, { ["Content-Type"] = "application/json" })
end

--- `id` is nil when the request could not be read.
local function send_error(status, id, code, message, data)
  return send(status, json.encode({ jsonrpc = "2.0", id = id, error = { code = code, message = message, data = data } }))
end

--- A result, with the fields that the clients before 2026-07-28 ignore.
local function encode_result(id, result)
  result.resultType = "complete"
  result._meta = { [META .. "serverInfo"] = { name = soaig.service.get().name, version = soaig.version } }
  return json.encode({ jsonrpc = "2.0", id = id, result = result })
end

--- What a tool answers. The model reads the text, errors included.
local function encode_answer(id, text, is_error)
  -- A client refuses a whole message that is not valid UTF-8.
  local _, _, invalid = ngx.re.find(text, "^", "u")
  if invalid then
    text = text:gsub("[\128-\255]", "?")
  end
  return encode_result(id, { content = { { type = "text", text = text } }, isError = is_error })
end

local function is_request(message)
  if not is_object(message) or message.jsonrpc ~= "2.0" or type(message.method) ~= "string" then
    return false
  end
  local id = type(message.id)
  return id == "string" or id == "number" or id == "nil"
end

--- Reads the JSON-RPC message. Answers and returns nil when it is not one.
local function read_message()
  local size = soaig.request.body_size()
  if not size or size > MAX_MESSAGE_BYTES then
    return send_error(413, nil, INVALID_REQUEST, "The message is too large.")
  end
  local message = json.decode(soaig.request.body(MAX_MESSAGE_BYTES) or "")
  if message == nil then
    return send_error(400, nil, PARSE_ERROR, "The body is not valid JSON.")
  end
  if not is_request(message) then
    return send_error(400, nil, INVALID_REQUEST, "One JSON-RPC request is expected.")
  end
  message.params = message.params or {}
  if not is_object(message.params) then
    return send_error(400, message.id, INVALID_PARAMS, "params must be an object.")
  end
  return message
end

-- versions ------------------------------------------------------------------

--- Value of a header that may be encoded, because names are not always ASCII.
local function decoded_header(name)
  local value = soaig.request.header(name)
  local encoded = value and value:match("^=%?base64%?(.*)%?=$")
  if encoded then
    return ngx.decode_base64(encoded)
  end
  return value
end

--- The headers that intermediaries trust must say the same as the body.
local function check_headers(message, version)
  local expected = { ["MCP-Protocol-Version"] = version, ["Mcp-Method"] = message.method }
  if message.method == "tools/call" then
    expected["Mcp-Name"] = message.params.name
  elseif message.method == "resources/read" then
    expected["Mcp-Name"] = message.params.uri
  end
  for name, value in pairs(expected) do
    if decoded_header(name) ~= value then
      return send_error(400, message.id, HEADER_MISMATCH, "The header " .. name .. " does not match the body.")
    end
  end
  return true
end

--- Checks how a request describes itself. Returns whether it is a modern one, or
-- nil after an error.
local function check_version(message)
  local header = soaig.request.header("MCP-Protocol-Version")
  local meta = is_object(message.params._meta) and message.params._meta or {}
  local version = meta[META .. "protocolVersion"]
  local announced = version or header
  if message.method == "initialize" or not announced or IS_LEGACY[announced] then
    return false
  end
  if announced ~= MODERN then
    return send_error(400, message.id, UNSUPPORTED_VERSION, "Unsupported protocol version",
      { supported = VERSIONS, requested = announced })
  end
  if not version or not is_object(meta[META .. "clientCapabilities"]) then
    return send_error(400, message.id, INVALID_PARAMS, "_meta must hold the protocol version and the client capabilities.")
  end
  return check_headers(message, version)
end

local PROTOCOL_HEADERS = {
  "Accept-Encoding", "Content-Type", "Last-Event-ID", "MCP-Protocol-Version", "Mcp-Method", "Mcp-Name", "Mcp-Session-Id",
}

local function set_headers(request)
  for _, name in ipairs(PROTOCOL_HEADERS) do
    soaig.request.clear_header(name)
  end
  soaig.request.set_header("Accept", "application/json, */*;q=0.5")
  if request.body then
    soaig.request.set_header("Content-Type", "application/json")
  end
  for name, value in pairs(request.headers) do
    soaig.request.set_header(name, value)
  end
end

-- methods -------------------------------------------------------------------

local methods = {}

--- Sends a result that the client may keep.
local function send_cacheable(message, result)
  result.ttlMs, result.cacheScope = LIST_TTL_MS, "private"
  return send(200, encode_result(message.id, result))
end

local function capabilities(conf)
  if conf.has_views then
    return { tools = {}, resources = {}, extensions = { [views.EXTENSION] = {} } }
  end
  return { tools = {} }
end

methods["initialize"] = function(conf, message)
  local requested = message.params.protocolVersion
  return send(200, encode_result(message.id, {
    protocolVersion = IS_LEGACY[requested] and requested or LEGACY,
    capabilities = capabilities(conf),
    serverInfo = { name = soaig.service.get().name, version = soaig.version },
    instructions = conf.instructions,
  }))
end

methods["server/discover"] = function(conf, message)
  return send_cacheable(message, {
    supportedVersions = VERSIONS,
    capabilities = capabilities(conf),
    instructions = conf.instructions,
  })
end

methods["ping"] = function(_, message)
  return send(200, encode_result(message.id, {}))
end

methods["tools/list"] = function(conf, message)
  local definitions = {}
  for _, tool in ipairs(conf.tools) do
    if soaig.route.serves(tool.method, tool.sample_path) then
      definitions[#definitions + 1] = tool.definition
    end
  end
  local result = encode_result(message.id, { ttlMs = LIST_TTL_MS, cacheScope = "private" })
  local _, start = result:find('"result":{', 1, true)
  local list = '"tools":[' .. table.concat(definitions, ",") .. "],"
  return send(200, result:sub(1, start) .. list .. result:sub(start + 1))
end

--- The methods that only exist when a tool has a view.
local view_methods = {}

view_methods["resources/list"] = function(_, message)
  return send_cacheable(message, { resources = { views.RESOURCE } })
end

-- Some clients ask for the templates as soon as there are resources.
view_methods["resources/templates/list"] = function(_, message)
  return send_cacheable(message, { resourceTemplates = json.empty_array })
end

view_methods["resources/read"] = function(_, message)
  if message.params.uri ~= views.URI then
    return send_error(200, message.id, INVALID_PARAMS, "Resource not found", { uri = message.params.uri })
  end
  return send_cacheable(message, { contents = { views.CONTENT } })
end

methods["tools/call"] = function(conf, message)
  local id, arguments = message.id, message.params.arguments
  local tool = conf.by_name[message.params.name]
  if not tool then
    return send_error(200, id, INVALID_PARAMS, "Unknown tool: " .. tostring(message.params.name))
  end
  if arguments == nil then
    arguments = {}
  end
  if not is_object(arguments) then
    return send_error(200, id, INVALID_PARAMS, "arguments must be an object.")
  end

  local state = soaig.state("mcp")
  state.id, state.tool, state.failed = id, tool.name, true
  local request, err = tools.request(tool, arguments)
  if request then
    state.pending, err = soaig.request.rewrite(request)
  end
  if not state.pending then
    return send(200, encode_answer(id, err, true))
  end
  set_headers(request)
end

-- phases --------------------------------------------------------------------

--- Checks what does not depend on the message. Answers and returns false when the
-- client is refused.
local function check_client(conf)
  -- A page of another site must not use the network position of its visitor.
  local origin = soaig.request.header("Origin")
  if origin and not conf.origins[origin:lower()] then
    soaig.response.error(403, "forbidden", "This website may not connect.")
    return false
  end
  if soaig.request.method() ~= "POST" then
    soaig.response.error(405, "method_not_allowed", "MCP messages are sent with POST.", { Allow = "POST" })
    return false
  end
  return true
end

local function answer(conf, message)
  local modern = check_version(message)
  if modern == nil then
    return
  end
  local method = methods[message.method] or conf.has_views and view_methods[message.method]
  if not method then
    return send_error(modern and 404 or 200, message.id, METHOD_NOT_FOUND, "Method not found")
  end
  return method(conf, message)
end

function _M.access(conf)
  if soaig.request.route_path() ~= conf.path or not check_client(conf) then
    return
  end
  local message = read_message()
  if not message then
    return
  end
  if message.id == nil then
    -- A notification: there is nothing to answer.
    return soaig.response.exit(202)
  end
  return answer(conf, message)
end

local TEXT_TYPES = { "^text/", "json", "xml", "yaml", "javascript", "^application/x%-www%-form%-urlencoded" }

local function is_text(headers)
  if headers["content-encoding"] then
    return false
  end
  local kind = headers["content-type"]
  if not kind then
    return true
  end
  for _, pattern in ipairs(TEXT_TYPES) do
    if kind:lower():find(pattern) then
      return true
    end
  end
  return false
end

--- Headers that describe the answer of the service, not the message around it.
local ANSWER_HEADERS = {
  "Accept-Ranges", "Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Length", "ETag", "Expires",
  "Last-Modified", "Location", "Set-Cookie",
}

function _M.header_filter()
  local state = soaig.state("mcp")
  if not state.pending then
    return
  end
  local headers = soaig.response.headers()
  state.status, state.is_text, state.content_type = soaig.response.status(), is_text(headers), headers["content-type"]
  state.chunks, state.size = {}, 0
  for _, name in ipairs(ANSWER_HEADERS) do
    soaig.response.set_header(name, nil)
  end
  soaig.response.set_status(200)
  soaig.response.set_header("Content-Type", "application/json")
end

--- Text of the result, and whether the call failed.
local function answer_of(state, max_response_size)
  if state.size > max_response_size then
    return "The answer of the API is too large: more than " .. max_response_size .. " bytes. Ask for less.", true
  end
  local body = table.concat(state.chunks)
  if body ~= "" and not state.is_text then
    return "The API answered with " .. (state.content_type or "encoded content") .. ", which is not text.", true
  end
  if state.status < 300 and body ~= "" then
    return body, false
  end
  return "The API answered with the status " .. state.status .. ".\n" .. body, state.status >= 300
end

function _M.body_filter(conf)
  local state = soaig.state("mcp")
  if not state.chunks then
    return
  end
  local chunk = soaig.response.chunk() or ""
  state.size = state.size + #chunk
  if state.size <= conf.max_response_size then
    state.chunks[#state.chunks + 1] = chunk
  end
  if not soaig.response.last_chunk() then
    return soaig.response.set_chunk(nil)
  end
  local text, failed = answer_of(state, conf.max_response_size)
  state.failed, state.chunks = failed, nil
  soaig.response.set_chunk(encode_answer(state.id, text, failed))
end

function _M.log()
  local state = soaig.state("mcp")
  if state.tool then
    local route = soaig.route.get()
    soaig.metrics.inc(CALLS, soaig.metrics.labels({
      { "workspace", route.workspace }, { "route", route.name }, { "tool", state.tool },
      { "result", state.failed and "error" or "success" },
    }))
  end
end

return _M
