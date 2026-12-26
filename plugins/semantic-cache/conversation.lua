--- Reads what an agent sends to its model: the question that it works on, what it did
-- since, and everything else that may change the answer.
local cjson = require "cjson.safe"

local _M = {}

-- A longer one is a document rather than a question, and models of embeddings have limits.
local MAX_QUESTION_BYTES = 8000

-- Fields that make the answer depend on more than the request.
local OUTSIDE = { "conversation", "container", "mcp_servers", "web_search_options" }

-- The client runs these tools itself. The provider runs the others, without showing it.
local TOOLS_OF_CLIENT = { ["function"] = true, custom = true }

local function is_on(value)
  return value and value ~= cjson.null
end

local function list(value)
  return type(value) == "table" and value or {}
end

--- True when nothing but the request decides of the answer, and there is only one.
local function is_repeatable(request)
  for _, name in ipairs(OUTSIDE) do
    if is_on(request[name]) then
      return false
    end
  end
  for _, tool in ipairs(list(request.tools)) do
    if type(tool) ~= "table" or is_on(tool.type) and not TOOLS_OF_CLIENT[tool.type] then
      return false
    end
  end
  return not is_on(request.n) or request.n == 1
end

--- Number of blocks of a message, and how many have this type.
local function count_blocks(content, kind)
  local found = 0
  for _, block in ipairs(list(content)) do
    found = found + (type(block) == "table" and block.type == kind and 1 or 0)
  end
  return #list(content), found
end

--- Text of a message, or nil when it holds something else, such as an image.
local function text_of(content)
  if type(content) == "string" then
    return content
  end
  local total, texts = count_blocks(content, "text")
  if total == 0 or texts < total then
    return nil
  end
  local parts = {}
  for i, block in ipairs(content) do
    parts[i] = tostring(block.text)
  end
  return table.concat(parts, "\n")
end

--- Adds the names of the tools that a message of the model calls. Returns false when it
-- calls none. OpenAI puts the calls beside the content, and Anthropic inside.
local function note_tools(message, names)
  local before = #names
  for _, call in ipairs(list(message.tool_calls)) do
    names[#names + 1] = list(call["function"] or call.custom).name or ""
  end
  for _, block in ipairs(list(message.content)) do
    if list(block).type == "tool_use" then
      names[#names + 1] = block.name or ""
    end
  end
  return #names > before
end

--- What a message is after the last question: "question", "step" for a tool that is
-- called or its result, or nil for anything else.
local function kind_of(message, names)
  if message.role == "tool" then
    return "step"
  elseif message.role == "assistant" then
    return note_tools(message, names) and "step" or nil
  elseif message.role ~= "user" then
    return nil
  end
  local total, results = count_blocks(message.content, "tool_result")
  if results == 0 then
    return "question"
  end
  return results == total and "step" or nil
end

--- Place of the last question, and the names of the tools called since. Returns nil when
-- the conversation has another shape.
local function find_question(messages)
  local names = {}
  for i = #messages, 1, -1 do
    local kind = kind_of(list(messages[i]), names)
    if kind ~= "step" then
      return kind and i, names
    end
  end
end

-- What links a tool to its result changes each time that an agent runs.
local LINKS = { tool_call_id = true, tool_use_id = true }
local CALLS = { ["function"] = true, custom = true, tool_use = true }

local function is_link(object, name)
  return LINKS[name] or name == "id" and CALLS[object.type]
end

--- Writes a value in one way only: the order of the fields in a table of Lua changes.
local function write(value, out)
  if type(value) ~= "table" then
    local text = tostring(value)
    out[#out + 1] = type(value) .. #text .. ":" .. text
    return
  end
  local names = {}
  for name in pairs(value) do
    if not is_link(value, name) then
      names[#names + 1] = name
    end
  end
  table.sort(names)
  out[#out + 1] = "{" .. #names
  for _, name in ipairs(names) do
    write(name, out)
    write(value[name], out)
  end
end

--- Everything in the request but the question and what follows it, as text.
local function context_of(request, place)
  local rest, before, asked = {}, {}, {}
  for name, value in pairs(request) do
    rest[name] = value
  end
  for name, value in pairs(request.messages[place]) do
    asked[name] = name ~= "content" and value or nil
  end
  for i = 1, place - 1 do
    before[i] = request.messages[i]
  end
  rest.messages = { before, asked }
  local out = {}
  write(rest, out)
  return table.concat(out)
end

--- Reads a request in the format of Chat Completions or of Messages. Returns nil when its
-- answer cannot be kept, or:
--   question  text of the last question
--   context   everything else that may change the answer, as text
--   tools     names of the tools called since the question
function _M.read(request)
  if type(request.messages) ~= "table" or not is_repeatable(request) then
    return nil
  end
  local place, tools = find_question(request.messages)
  local question = place and text_of(request.messages[place].content)
  if not question or not question:find("%S") or #question > MAX_QUESTION_BYTES then
    return nil
  end
  return { question = question, context = context_of(request, place), tools = tools }
end

-- What an answer says when the model has nothing more to ask nor to say. In the text of a
-- model, these quotes would have a backslash.
local ENDS = {
  chat = { reason = '"finish_reason"%s*:%s*"stop"', stream = "\ndata:%s*%[DONE%]" },
  messages = { reason = '"stop_reason"%s*:%s*"end_turn"', stream = '"type"%s*:%s*"message_stop"' },
}

--- True for a whole answer that ends the work of the agent. Some servers write "stop"
-- after a call to a tool too.
function _M.is_final(operation, streamed, body)
  local ends = ENDS[operation]
  if not body:find(ends.reason) or body:find('"tool_calls"%s*:%s*%[%s*{') then
    return false
  end
  if streamed then
    return body:find(ends.stream) ~= nil
  end
  return cjson.decode(body) ~= nil
end

return _M
