--- Rules that choose which answers to keep. Their conditions are written as the ones of the
-- plugin waf. They run for each request, so there is no regular expression: some of them
-- would take seconds on a text that a client chose.
local soaig = require "soaig"

local _M = {}

local function text_parts(pattern)
  local parts = {}
  for part in (pattern .. "*"):gmatch("([^*]*)%*") do
    parts[#parts + 1] = part
  end
  return parts
end

--- Returns a function that tells whether a text is like `pattern`, where * stands for
-- any text. It reads the text once, whatever the pattern.
local function wildcard(pattern)
  local parts = text_parts(pattern)
  local first, last = parts[1], parts[#parts]
  if #parts == 1 then
    return function(text) return text == pattern end
  end
  return function(text)
    if text:sub(1, #first) ~= first then
      return false
    end
    local from = #first + 1
    for i = 2, #parts - 1 do
      local _, stop = text:find(parts[i], from, true)
      if not stop then
        return false
      end
      from = stop + 1
    end
    local start_of_last = #text - #last + 1
    return start_of_last >= from and text:sub(start_of_last) == last
  end
end

local function decode(text)
  return (text:gsub("%%(%x%x)", function(hex) return string.char(tonumber(hex, 16)) end))
end

--- Every cookie by name, with the list of its values.
local function cookies()
  local found = {}
  local header = soaig.request.headers().cookie or ""
  if type(header) == "table" then
    header = table.concat(header, ";")
  end
  for name, value in header:gmatch("([^=;%s]+)%s*=%s*([^;]*)") do
    found[name] = found[name] or {}
    table.insert(found[name], (value:gsub("%s+$", "")))
  end
  return found
end

--- Each of them returns values by name.
local FIELDS = {
  ARGS = function() return soaig.request.queries() end,
  REQUEST_COOKIES = cookies,
  REQUEST_FILENAME = function() return { path = decode(soaig.request.path()) } end,
  REQUEST_HEADERS = function() return soaig.request.headers() end,
}

local OPERATORS = {
  equals = function(value) return function(text) return text == value end end,
  contains = function(value) return function(text) return text:find(value, 1, true) ~= nil end end,
  starts_with = function(value) return function(text) return text:sub(1, #value) == value end end,
  ends_with = function(value) return function(text) return text:sub(-#value) == value end end,
  wildcard = wildcard,
}

--- One test that passes when one of `tests` does.
local function any(tests)
  return function(text)
    for _, test in ipairs(tests) do
      if test(text) then
        return true
      end
    end
    return false
  end
end

local function compile_all(values, compile)
  local tests = {}
  for i, value in ipairs(values) do
    tests[i] = compile(value)
  end
  return any(tests)
end

--- Tells whether one of the values of a name passes the test. A parameter without a
-- value holds true.
local function passes(value, test)
  if type(value) == "table" then
    for _, item in ipairs(value) do
      if passes(item, test) then
        return true
      end
    end
    return false
  end
  return test(value == true and "" or value)
end

local function compile_condition(condition)
  local field, name = condition.field:match("^([^:]+):?(.*)$")
  if field == "REQUEST_HEADERS" then
    name = name:lower()
  end
  local values_of = FIELDS[field]
  local is_wanted = wildcard(name == "" and "*" or name)
  local test = compile_all(condition.values, OPERATORS[condition.operator])
  local found, missing = not condition["not"], condition["not"] == true
  return function()
    for key, value in pairs(values_of()) do
      if is_wanted(key) and passes(value, test) then
        return found
      end
    end
    return missing
  end
end

local function compile_rule(rule)
  local conditions = {}
  for i, condition in ipairs(rule.conditions or {}) do
    conditions[i] = compile_condition(condition)
  end
  return function()
    for _, is_true in ipairs(conditions) do
      if not is_true() then
        return false
      end
    end
    return true
  end
end

--- Returns a function that finds the first rule for the current request, or nil.
function _M.compile(rules)
  local matches = {}
  for i, rule in ipairs(rules) do
    matches[i] = compile_rule(rule)
  end
  return function()
    for i, is_for_request in ipairs(matches) do
      if is_for_request() then
        return rules[i]
      end
    end
  end
end

--- Returns a function that removes the parameters with these names from a query. The rest
-- stays as the client wrote it.
function _M.query_filter(names)
  if #names == 0 then
    return function(query) return query end
  end
  local is_ignored = compile_all(names, wildcard)
  return function(query)
    local kept = {}
    for parameter in query:gmatch("[^&]+") do
      if not is_ignored(decode(parameter:match("^[^=]*"))) then
        kept[#kept + 1] = parameter
      end
    end
    return table.concat(kept, "&")
  end
end

return _M
