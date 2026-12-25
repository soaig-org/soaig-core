--- Memory that the workers share, for what the plugins count. Each plugin has its own
-- keys. When it is full, the values that were used the longest ago leave: nothing there
-- may be worth an error.
local _M = {}

--- Returns the memory of a plugin:
--   add(key, amount, seconds)  adds to a number, which leaves after so many seconds
--   get(key)                   value of a key, or nil
--   keys()                     every key that still has a value
function _M.of(plugin)
  local prefix = plugin .. ":"
  local memory = {}

  function memory.add(key, amount, seconds)
    return ngx.shared.soaig_plugins:incr(prefix .. key, amount, 0, seconds)
  end

  function memory.get(key)
    return ngx.shared.soaig_plugins:get(prefix .. key)
  end

  function memory.keys()
    local keys = {}
    for _, key in ipairs(ngx.shared.soaig_plugins:get_keys(0)) do
      if key:sub(1, #prefix) == prefix then
        keys[#keys + 1] = key:sub(#prefix + 1)
      end
    end
    return keys
  end

  return memory
end

return _M
