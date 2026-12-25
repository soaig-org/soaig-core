--- Tokens that a call to a model consumes: an estimate before the call, then what the
-- provider reported. See soaig.llm.start for the fields of a call.
local ceil = math.ceil

local _M = {}

local BYTES_PER_TOKEN = 4
-- Long texts without any space are images or files in base64. Providers count
-- them by size of the image, which is not known here.
local MEDIA_BYTES = 2000
local MEDIA_TOKENS = 1500

local LIMITS = { "max_completion_tokens", "max_output_tokens", "max_tokens" }

-- The client left, or the gateway stopped waiting: the provider went on.
local ABANDONED = { [499] = true, [504] = true }

--- Tokens in a value of the request: a rough estimate, made without the tokenizer
-- of the model.
local function count(value)
  if type(value) == "table" then
    local total = 0
    for _, item in pairs(value) do
      total = total + count(item)
    end
    return total
  end
  if type(value) ~= "string" then
    return 0
  end
  if #value > MEDIA_BYTES and not value:find("[ \n]") then
    return MEDIA_TOKENS
  end
  return #value / BYTES_PER_TOKEN
end

--- A provider may read only one of the limits: the largest counts.
local function expected_output(call, most)
  if call.operation == "embeddings" then
    return 0
  end
  local largest
  for _, name in ipairs(LIMITS) do
    local limit = call.request[name]
    -- JSON can hold a negative number, and the parser accepts NaN: neither may give
    -- tokens back.
    if type(limit) == "number" and limit >= 0 then
      largest = math.max(largest or 0, limit)
    end
  end
  return math.min(most, largest or math.huge)
end

--- What a call may consume, with `most` tokens of output.
function _M.estimate(call, most)
  return { input = ceil(count(call.request)), cached_input = 0, cache_write = 0, output = ceil(expected_output(call, most)) }
end

--- What a call consumed in the end, or nil when it consumed nothing.
function _M.final(call, status, estimate)
  if call.cached or status >= 400 and not ABANDONED[status] then
    return nil
  end
  local usage = call.usage or estimate
  local output = usage.output
  if not (call.usage and call.complete) then
    -- The stream was cut, or did not tell. Each event held one token or more.
    output = math.max(output, estimate.output, call.events or 0)
  end
  return {
    input = math.max(0, usage.input - usage.cached_input - usage.cache_write),
    cached_input = usage.cached_input, cache_write = usage.cache_write, output = output,
  }
end

return _M
