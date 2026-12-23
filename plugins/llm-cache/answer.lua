--- Tells which calls to a model can be answered twice in the same way, and which
-- answers are whole.
local cjson = require "cjson.safe"

local _M = {}

local function is_on(value)
  return value and value ~= cjson.null
end

-- The client runs these tools itself, from the answer. The provider runs the others:
-- they read the present state of something, or change it.
local TOOLS_OF_CLIENT = { ["function"] = true, custom = true }

-- Fields that make the answer depend on more than the request.
local OUTSIDE = { "conversation", "container", "mcp_servers", "web_search_options" }

--- True when the answer only depends on what the request says.
function _M.is_repeatable(request)
  for _, name in ipairs(OUTSIDE) do
    if is_on(request[name]) then
      return false
    end
  end
  for _, tool in ipairs(type(request.tools) == "table" and request.tools or {}) do
    if type(tool) ~= "table" or is_on(tool.type) and not TOOLS_OF_CLIENT[tool.type] then
      return false
    end
  end
  return true
end

-- What a stream says when the model has finished. In the text of a model, the quotes
-- would have a backslash and the ends of lines too.
local ENDS = {
  chat = "\ndata:%s*%[DONE%]",
  responses = '"type"%s*:%s*"response%.completed"',
  messages = '"type"%s*:%s*"message_stop"',
}

local function is_whole_stream(operation, body)
  return ENDS[operation] ~= nil and body:find(ENDS[operation]) ~= nil and not body:find('\ndata:%s*{%s*"error"')
    and not body:find('^data:%s*{%s*"error"')
end

--- True for an answer that the model finished. A connection that broke, or an error in
-- the middle of a stream, also comes with the status 200.
function _M.is_whole(operation, streamed, body)
  if streamed then
    return is_whole_stream(operation, body)
  end
  local document = cjson.decode(body)
  return type(document) == "table" and not is_on(document.error)
    and (not is_on(document.status) or document.status == "completed")
end

return _M
