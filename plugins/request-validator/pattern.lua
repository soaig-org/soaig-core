--- Regular expressions of a document, which follow JavaScript, for the engine of nginx.
local _M = {}

-- The document chooses the expression and the client the text: without a limit, "^(a+)+$"
-- would keep the worker busy. At this one, a search takes about a millisecond.
local LIMIT = "(*LIMIT_MATCH=100000)"

-- An escaped character, a class or a "$".
local TOKEN = [[\\.|\[(?:\\.|[^\]\\])*\]|\$]]

--- Writes "\u00e9" as this engine reads it, and "$" as the end of the text: here, it may
-- also come before the last end of line.
local function translate(source)
  local expression = source:gsub("\\(.)(%x?%x?%x?%x?)", function(character, code)
    return character == "u" and #code == 4 and "\\x{" .. code .. "}" or nil
  end)
  return LIMIT .. ngx.re.gsub(expression, TOKEN, function(token)
    return token[0] == "$" and "\\z" or token[0]
  end, "jos")
end

--- Returns a function that tells whether a text matches, or nil when the expression is
-- not valid. The answer is nil for a text that takes too long, or that is not in UTF-8.
function _M.compile(source)
  local expression = translate(source)
  local _, _, invalid = ngx.re.find("", expression, "ju")
  if invalid then
    return nil
  end
  return function(text)
    local from, _, err = ngx.re.find(text, expression, "jou")
    if err then
      return nil
    end
    return from ~= nil
  end
end

return _M
