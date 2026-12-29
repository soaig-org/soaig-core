--- Chooses which MCP tools each consumer sees and calls. It runs before the plugin mcp,
-- which turns a call into a request to the API: from there, nothing tells it from a
-- direct one. So the route only serves the endpoint of the agents.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "tool-acl", version = "0.1.0", priority = 860 }

local MAX_MESSAGE_BYTES = 1048576
local INVALID_REQUEST, INVALID_PARAMS, INTERNAL_ERROR = -32600, -32602, -32603

local json = cjson.new()
json.decode_array_with_array_mt(true)
-- Enough for every integer that JavaScript represents exactly.
json.encode_number_precision(16)

-- configuration -------------------------------------------------------------

--- Splits the names of tools into whole ones and beginnings, which end with "*".
local function prepare_tools(patterns)
  local tools = { names = {}, prefixes = {} }
  for _, pattern in ipairs(patterns) do
    if pattern:sub(-1) == "*" then
      tools.prefixes[#tools.prefixes + 1] = pattern:sub(1, -2)
    else
      tools.names[pattern] = true
    end
  end
  return tools
end

function _M.prepare(config)
  local rules = {}
  for i, rule in ipairs(config.rules) do
    local consumers = {}
    for _, name in ipairs(rule.consumers or {}) do
      consumers[name] = true
    end
    rules[i] = { groups = rule.groups or {}, consumers = consumers, tools = prepare_tools(rule.tools) }
  end
  return { path = config.path, everyone = prepare_tools(config.everyone), rules = rules }
end

-- rules ---------------------------------------------------------------------

local function has_tool(tools, name)
  if tools.names[name] then
    return true
  end
  for _, prefix in ipairs(tools.prefixes) do
    if name:sub(1, #prefix) == prefix then
      return true
    end
  end
  return false
end

local function concerns(rule, consumer)
  if rule.consumers[consumer.name] then
    return true
  end
  for _, group in ipairs(rule.groups) do
    if soaig.consumer.in_group(group) then
      return true
    end
  end
  return false
end

--- Tells whether the current client may use a tool.
local function is_allowed(conf, name)
  if type(name) ~= "string" then
    return false
  end
  if has_tool(conf.everyone, name) then
    return true
  end
  local consumer = soaig.consumer.get()
  for _, rule in ipairs(consumer and conf.rules or {}) do
    if has_tool(rule.tools, name) and concerns(rule, consumer) then
      return true
    end
  end
  return false
end

-- messages ------------------------------------------------------------------

local function encode_error(id, code, message)
  return json.encode({ jsonrpc = "2.0", id = id, error = { code = code, message = message } })
end

local function send_error(status, id, code, message)
  return soaig.response.exit(status, encode_error(id, code, message), { ["Content-Type"] = "application/json" })
end

--- Refuses a tool with the answer of the plugin mcp for one that does not exist, so that
-- nobody learns which ones do. Only the logs tell the difference.
local function refuse_tool(id, name)
  if type(name) == "string" and name:find("^[%w_-]+$") and #name <= 64 then
    soaig.request.annotate("refused_tool", name)
  end
  return send_error(200, id, INVALID_PARAMS, "Unknown tool: " .. tostring(name))
end

function _M.access(conf)
  if soaig.request.route_path() ~= conf.path then
    return soaig.response.error(403, "forbidden", "This route only serves its MCP tools.")
  end
  local body = soaig.request.method() == "POST" and soaig.request.body(MAX_MESSAGE_BYTES)
  if not body then
    -- There is no call without a message: the plugin mcp explains what it expects.
    return
  end
  local message = json.decode(body)
  if type(message) ~= "table" or type(message.method) ~= "string" then
    return send_error(400, nil, INVALID_REQUEST, "One JSON-RPC request of 1 MB at most is expected.")
  end
  if message.method == "tools/list" then
    soaig.state("tool-acl").id = message.id
  elseif message.method == "tools/call" then
    local name = type(message.params) == "table" and message.params.name
    if not is_allowed(conf, name) then
      return refuse_tool(message.id, name)
    end
  end
end

-- list of the tools ---------------------------------------------------------

--- Encodes a value with its keys in order. Lua has none: without this, the same list would
-- change from one answer to the next, and the prompt that holds it would miss the cache of
-- the model provider.
local function encode_sorted(value)
  if type(value) ~= "table" then
    return json.encode(value)
  end
  local parts = {}
  if getmetatable(value) == cjson.array_mt then
    for i, item in ipairs(value) do
      parts[i] = encode_sorted(item)
    end
    return "[" .. table.concat(parts, ",") .. "]"
  end
  for name in pairs(value) do
    parts[#parts + 1] = name
  end
  table.sort(parts)
  for i, name in ipairs(parts) do
    parts[i] = json.encode(name) .. ":" .. encode_sorted(value[name])
  end
  return "{" .. table.concat(parts, ",") .. "}"
end

--- Keeps the tools of the client in an answer to tools/list. Returns nil when it cannot
-- be read.
local function filter(conf, text)
  local answer = json.decode(text)
  if type(answer) ~= "table" then
    return nil
  end
  if answer.error then
    return text
  end
  local tools = type(answer.result) == "table" and answer.result.tools
  if type(tools) ~= "table" then
    return nil
  end
  local kept = setmetatable({}, cjson.array_mt)
  for _, tool in ipairs(tools) do
    if type(tool) == "table" and is_allowed(conf, tool.name) then
      kept[#kept + 1] = tool
    end
  end
  answer.result.tools = kept
  return encode_sorted(answer)
end

function _M.header_filter()
  if soaig.state("tool-acl").id ~= nil then
    soaig.response.set_header("Content-Length", nil)
  end
end

function _M.body_filter(conf)
  local state = soaig.state("tool-acl")
  if state.id == nil then
    return
  end
  state.chunks = state.chunks or {}
  state.chunks[#state.chunks + 1] = soaig.response.chunk()
  soaig.response.set_chunk(nil)
  if soaig.response.last_chunk() then
    soaig.response.set_chunk(filter(conf, table.concat(state.chunks))
      or encode_error(state.id, INTERNAL_ERROR, "The list of the tools cannot be read."))
  end
end

return _M
