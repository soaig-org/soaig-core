--- Masks the values of a JSON document and leaves the rest byte for byte: writing it
-- again would reorder its fields, and lose the prompt cache of the provider.
local cjson = require "cjson.safe"
local values = require "plugins.secret-mask.values"

local _M = {}

-- A text, or a number outside of them that is long enough for a card.
local TOKEN = [["(?:[^"\\]++|\\.)*+"|(?<![0-9.eE+-])[2-6][0-9]{13,18}(?![0-9.eE])]]

-- "a@b.fr" with its quotes. Most names of fields are shorter than any value to mask.
local SHORTEST = 8

-- Texts and numbers read before the worker serves other requests.
local STEP = 2000

local mask_tokens

local function list(value)
  return type(value) == "table" and value or {}
end

--- Thoughts of the model in the format of Anthropic. They are signed: the provider
-- refuses them when they change, and it wrote them.
local function thoughts(document)
  local signed = {}
  for _, message in ipairs(list(document.messages)) do
    for _, block in ipairs(list(list(message).content)) do
      if list(block).type == "thinking" and list(message).role == "assistant" and type(block.thinking) == "string" then
        signed[block.thinking] = true
      end
    end
  end
  return signed
end

--- Masks a text. The arguments of a tool are often a JSON document inside a text, which
-- must stay one.
local function mask_text(found, text)
  if text:find("^%s*[{%[]") and type(cjson.decode(text)) == "table" then
    return mask_tokens(found, text)
  end
  return values.mask(found, text)
end

--- Masks a token, written in JSON.
local function mask_token(found, token)
  if token:sub(1, 1) ~= '"' then
    local masked = values.mask(found, token)
    return masked == token and token or cjson.encode(masked)
  end
  local text = token:find("\\", 1, true) and cjson.decode(token) or token:sub(2, -2)
  if found.signed[text] then
    return token
  end
  local masked = mask_text(found, text)
  return masked == text and token or cjson.encode(masked)
end

function mask_tokens(found, text)
  local parts, copied, context = {}, 0, {}
  while true do
    local from, to, err = ngx.re.find(text, TOKEN, "jos", context)
    -- An error ends the request: what was not read must not leave.
    assert(not err, err)
    if not from then
      break
    end
    found.tokens = found.tokens + 1
    if found.tokens % STEP == 0 then
      ngx.sleep(0)
    end
    if to - from + 1 >= SHORTEST then
      local token = text:sub(from, to)
      local masked = mask_token(found, token)
      if masked ~= token then
        parts[#parts + 1] = text:sub(copied + 1, from - 1)
        parts[#parts + 1] = masked
        copied = to
      end
    end
  end
  if copied == 0 then
    return text
  end
  parts[#parts + 1] = text:sub(copied + 1)
  return table.concat(parts)
end

--- Masks a document of these kinds of values. Returns nil when it is not one, or the
-- document, then how many values it had by kind.
function _M.mask(kinds, text)
  local document = cjson.decode(text)
  if type(document) ~= "table" then
    return nil
  end
  local found = values.start(kinds)
  found.signed, found.tokens = thoughts(document), 0
  return mask_tokens(found, text), found.counts
end

return _M
