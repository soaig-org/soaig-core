--- Files of the gateway.
local _M = {}

--- Returns the content of a file, or nil and a message.
function _M.read(name)
  local file, err = io.open(name, "rb")
  if not file then
    return nil, err
  end
  local content
  content, err = file:read("*a")
  file:close()
  return content, err
end

return _M
