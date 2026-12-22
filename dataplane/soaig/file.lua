--- Files of the gateway.
local ffi = require "ffi"

local _M = {}

ffi.cdef [[
typedef struct { size_t count; char **paths; char reserved[128]; } soaig_glob_t;
int glob(const char *pattern, int flags, void *on_error, soaig_glob_t *result);
void globfree(soaig_glob_t *result);
]]

--- Paths that match a shell pattern, in alphabetical order.
function _M.glob(pattern)
  local result = ffi.new("soaig_glob_t")
  local found = {}
  if ffi.C.glob(pattern, 0, nil, result) == 0 then
    for i = 0, tonumber(result.count) - 1 do
      found[i + 1] = ffi.string(result.paths[i])
    end
  end
  ffi.C.globfree(result)
  return found
end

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
