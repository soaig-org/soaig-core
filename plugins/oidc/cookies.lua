--- Cookies that the gateway keeps in the browser. The service never receives them.
local soaig = require "soaig"

local _M = {}

local function pairs_of(header)
  local list = {}
  for pair in header:gmatch("[^;]+") do
    local name, value = pair:match("^%s*([^=%s]+)%s*=%s*(.-)%s*$")
    list[#list + 1] = { name = name, value = value, text = pair:match("^%s*(.-)%s*$") }
  end
  return list
end

local function header()
  local value = soaig.request.headers().cookie or ""
  return type(value) == "table" and table.concat(value, "; ") or value
end

function _M.get(name)
  for _, pair in ipairs(pairs_of(header())) do
    if pair.name == name then
      return pair.value
    end
  end
end

--- Removes these cookies from the request.
function _M.hide(names)
  local kept, hidden = {}, false
  for _, pair in ipairs(pairs_of(header())) do
    if names[pair.name or ""] then
      hidden = true
    else
      kept[#kept + 1] = pair.text
    end
  end
  if not hidden then
    return
  end
  if #kept == 0 then
    soaig.request.clear_header("Cookie")
  else
    soaig.request.set_header("Cookie", table.concat(kept, "; "))
  end
end

--- Text of the header Set-Cookie. Scripts cannot read the cookie, and other sites cannot
-- send a form with it. "Lax" lets the provider lead the person back.
function _M.format(name, value, seconds, secure)
  return name .. "=" .. value .. "; Path=/; Max-Age=" .. seconds .. "; HttpOnly; SameSite=Lax"
    .. (secure and "; Secure" or "")
end

return _M
