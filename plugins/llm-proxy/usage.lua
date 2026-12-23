--- Reads what a model consumed in its answers, sent whole or as events.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = {}

-- An answer, or one event, above it goes through without being read.
_M.MAX_BYTES = 8 * 1024 * 1024

--- First value that can be a number of tokens, or 0.
local function count(...)
  for i = 1, select("#", ...) do
    local value = select(i, ...)
    if type(value) == "number" and value >= 0 and value < math.huge then
      return value
    end
  end
  return 0
end

local function object(value)
  return type(value) == "table" and value or {}
end

local readers = {}

function readers.openai(call, usage)
  -- The names differ between Chat Completions and Responses.
  local details = object(usage.prompt_tokens_details or usage.input_tokens_details)
  call.usage = {
    input = count(usage.prompt_tokens, usage.input_tokens),
    cached_input = count(details.cached_tokens),
    cache_write = count(details.cache_write_tokens),
    output = count(usage.completion_tokens, usage.output_tokens),
  }
  call.complete = true
end

--- Anthropic gives the input first, then totals that replace the previous ones,
-- and counts apart what goes through its cache.
function readers.anthropic(call, usage, event)
  local known = call.reported or {}
  local reported = {
    input = count(usage.input_tokens, known.input),
    cached_input = count(usage.cache_read_input_tokens, known.cached_input),
    cache_write = count(usage.cache_creation_input_tokens, known.cache_write),
    output = count(usage.output_tokens, known.output),
  }
  call.reported = reported
  call.usage = {
    input = reported.input + reported.cached_input + reported.cache_write,
    cached_input = reported.cached_input,
    cache_write = reported.cache_write,
    output = reported.output,
  }
  call.complete = event.type ~= "message_start"
end

--- Reads one document. Returns true when it only holds the consumption.
local function read_document(call, text)
  local document = object(cjson.decode(text))
  -- Events of Responses and of Anthropic hold the answer in a field.
  for _, holder in ipairs({ document, object(document.response), object(document.message) }) do
    if type(holder.usage) == "table" and not call.cached then
      readers[call.format](call, holder.usage, document)
    end
  end
  return type(document.usage) == "table" and type(document.choices) == "table" and #document.choices == 0
end

--- Reads one line of a stream. Returns false when the client must not see it.
local function read_line(call, line)
  if call.skip_blank then
    call.skip_blank = false
    if line:find("^\r?\n?$") then
      return false
    end
  end
  if line:sub(1, 5) ~= "data:" then
    return true
  end
  call.events = call.events + 1
  -- In the text of the model, the quotes would have a backslash.
  if not line:find('"usage"%s*:%s*{') then
    return true
  end
  if read_document(call, line:sub(6)) and call.hide_usage then
    call.skip_blank = true
    return false
  end
  return true
end

--- Text received and not read yet, or nil while the end of a line is missing.
local function whole_lines(call, chunk, last)
  local waiting = call.waiting
  waiting[#waiting + 1] = chunk
  call.waiting_bytes = call.waiting_bytes + #chunk
  local too_long = call.waiting_bytes > _M.MAX_BYTES
  if not (last or too_long or chunk:find("\n", 1, true)) then
    return nil
  end
  local text = table.concat(waiting)
  local rest = ""
  if not (last or too_long) then
    text, rest = text:match("^(.*\n)(.*)$")
  end
  call.waiting, call.waiting_bytes = { rest }, #rest
  return text
end

local function read_stream(call, chunk, last)
  if chunk ~= "" and not call.first_chunk then
    call.first_chunk = ngx.now() - call.started
  end
  local text = whole_lines(call, chunk, last)
  local shown = {}
  for line in (text or ""):gmatch("[^\n]*\n?") do
    if line ~= "" and read_line(call, line) then
      shown[#shown + 1] = line
    end
  end
  if call.hide_usage then
    soaig.response.set_chunk(table.concat(shown))
  end
end

local function read_answer(call, chunk, last)
  call.waiting_bytes = call.waiting_bytes + #chunk
  if call.waiting_bytes > _M.MAX_BYTES then
    call.waiting = {}
    return
  end
  call.waiting[#call.waiting + 1] = chunk
  if last then
    read_document(call, table.concat(call.waiting))
  end
end

--- Prepares the call before the first part of the answer.
function _M.start(call)
  local kind = soaig.response.headers()["content-type"]
  call.streamed = type(kind) == "string" and kind:find("text/event-stream", 1, true) ~= nil
  call.waiting, call.waiting_bytes, call.events = {}, 0, 0
end

--- Reads the current part of the answer.
function _M.read(call)
  local read = call.streamed and read_stream or read_answer
  read(call, soaig.response.chunk() or "", soaig.response.last_chunk())
end

return _M
