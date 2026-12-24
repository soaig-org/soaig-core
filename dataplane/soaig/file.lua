--- Files of the gateway.
local ffi = require "ffi"

local _M = {}

ffi.cdef [[
typedef struct { size_t count; char **paths; char reserved[128]; } soaig_glob_t;
int glob(const char *pattern, int flags, void *on_error, soaig_glob_t *result);
void globfree(soaig_glob_t *result);
void *malloc(size_t size);
void free(void *block);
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

local CHUNK_BYTES = 64 * 1024

--- Reads a large file outside of the memory of Lua. A text of this size would let
-- each worker keep as much garbage before it cleans its memory. Returns the bytes,
-- which are freed with this value, and their count, or nil and a message.
function _M.load(name)
  local file, err = io.open(name, "rb")
  if not file then
    return nil, err
  end
  local size
  size, err = file:seek("end")
  file:seek("set", 0)
  local block, count = size and ffi.C.malloc(math.max(1, size)), 0
  if block == nil then
    file:close()
    return nil, name .. ": " .. (err or "not enough memory")
  end
  local bytes = ffi.gc(ffi.cast("uint8_t *", block), ffi.C.free)
  while count < size do
    local chunk = file:read(math.min(CHUNK_BYTES, size - count))
    if not chunk then
      file:close()
      return nil, name .. ": the file changed while it was read"
    end
    ffi.copy(bytes + count, chunk, #chunk)
    count = count + #chunk
  end
  file:close()
  return bytes, count
end

-- The formats that change with each version, such as the ones of databases, write
-- their date at the end.
local SIGNATURE_BYTES = 4096

--- Size and last bytes of a large file, to notice a change without reading it all.
-- Returns nil and a message when it cannot be read.
function _M.signature(name)
  local file, err = io.open(name, "rb")
  if not file then
    return nil, err
  end
  local size, last
  size, err = file:seek("end")
  if size then
    file:seek("set", math.max(0, size - SIGNATURE_BYTES))
    last, err = file:read("*a")
  end
  file:close()
  return last and size .. ":" .. last, err
end

return _M
