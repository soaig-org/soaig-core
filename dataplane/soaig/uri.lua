--- Request path normalization.
-- The same normalized path is used for routing and sent to the upstream, so a
-- client cannot make the gateway authorize one path and forward another.
local byte = string.byte
local char = string.char
local concat = table.concat
local find = string.find
local gsub = string.gsub
local match = string.match
local sub = string.sub
local upper = string.upper

local _M = {}

local SLASH = byte("/")

local function decode_unreserved(hex)
  local c = char(tonumber(hex, 16))
  if find(c, "^[%w%-%._~]$") then
    return c
  end
  return "%" .. upper(hex)
end

local function remove_dot_segments(path)
  local out, n = {}, 0
  local trailing = false
  for segment in path:gmatch("[^/]+") do
    trailing = false
    if segment == ".." then
      n = n > 0 and n - 1 or 0
      trailing = true
    elseif segment == "." then
      trailing = true
    else
      n = n + 1
      out[n] = segment
    end
  end
  if n == 0 then
    return "/"
  end
  local result = "/" .. concat(out, "/", 1, n)
  if trailing or byte(path, #path) == SLASH then
    return result .. "/"
  end
  return result
end

--- Returns the normalized path of a raw request target, without its query.
-- Only unreserved characters are percent-decoded (RFC 3986, section 6.2.2), so
-- an encoded slash stays encoded.
function _M.normalize(target)
  if byte(target, 1) ~= SLASH then
    -- absolute-form: GET http://host/path
    target = match(target, "^%a[%w+.-]*://[^/?#]*(.*)$") or "/"
    if byte(target, 1) ~= SLASH then
      target = "/" .. target
    end
  end

  local stop = find(target, "[?#]")
  if stop then
    target = sub(target, 1, stop - 1)
  end

  if find(target, "%", 1, true) then
    target = gsub(target, "%%(%x%x)", decode_unreserved)
  end
  if find(target, "//", 1, true) or find(target, "/.", 1, true) then
    target = remove_dot_segments(target)
  end
  return target
end

--- Joins the base path of a service and the rest of the request path.
function _M.join(base, rest)
  if base == "" or base == "/" then
    if rest == "" then
      return "/"
    end
    return byte(rest, 1) == SLASH and rest or "/" .. rest
  end
  if rest == "" then
    return base
  end
  if byte(base, #base) == SLASH then
    base = sub(base, 1, -2)
  end
  return byte(rest, 1) == SLASH and base .. rest or base .. "/" .. rest
end

return _M
