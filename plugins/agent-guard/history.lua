--- Finds the tool calls in the history that an agent sends with each request.
-- Nothing is stored: a loop is already written there.
local _M = {}

local function list(value)
  return type(value) == "table" and value or {}
end

-- Each reader adds the tool calls of one message to `calls`, in order. It returns
-- true for a message of the user, which starts a new task.
local readers = {}

function readers.chat(message, calls)
  for _, call in ipairs(list(message.tool_calls)) do
    call = list(call)
    local tool = list(call["function"] or call.custom)
    calls[#calls + 1] = { name = tool.name, input = tool.arguments or tool.input }
  end
  return message.role == "user"
end

function readers.responses(item, calls)
  if item.type == "function_call" or item.type == "custom_tool_call" then
    calls[#calls + 1] = { name = item.name, input = item.arguments or item.input }
  end
  return item.role == "user"
end

function readers.messages(message, calls)
  local results = false
  for _, block in ipairs(list(message.content)) do
    block = list(block)
    if block.type == "tool_use" then
      calls[#calls + 1] = { name = block.name, input = block.input }
    end
    results = results or block.type == "tool_result"
  end
  -- The results of the tools come in a message of the user too.
  return message.role == "user" and not results
end

local FIELDS = { chat = "messages", messages = "messages", responses = "input" }

local function same(a, b)
  if type(a) ~= "table" or type(b) ~= "table" then
    return a == b
  end
  for name, value in pairs(a) do
    if not same(value, b[name]) then
      return false
    end
  end
  for name in pairs(b) do
    if a[name] == nil then
      return false
    end
  end
  return true
end

--- How many times in a row the last tool call was made, up to `limit`.
function _M.repeats(operation, request, limit)
  local messages, read = list(request[FIELDS[operation]]), readers[operation]
  local last, count = nil, 0
  for i = #messages, 1, -1 do
    local calls = {}
    local new_task = read(list(messages[i]), calls)
    for j = #calls, 1, -1 do
      last = last or calls[j]
      if not same(calls[j], last) then
        return count
      end
      count = count + 1
    end
    if new_task or count >= limit then
      break
    end
  end
  return count
end

return _M
