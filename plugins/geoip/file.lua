--- Large files, such as a database of addresses.
local ffi = require "ffi"

local _M = {}

ffi.cdef [[
void *malloc(size_t size);
void free(void *block);
size_t fread(void *target, size_t size, size_t count, void *file);
]]

function _M.exists(name)
  local file = io.open(name, "rb")
  return file ~= nil and file:close()
end

--- Reads a large file outside of the memory of Lua. A text of this size would let
-- each worker keep as much garbage before it cleans its memory, and so would the
-- texts of its parts. Returns the bytes,
-- which are freed with this value or by _M.free, and their count, or nil and a message.
function _M.load(name)
  local file, err = io.open(name, "rb")
  if not file then
    return nil, err
  end
  local size
  size, err = file:seek("end")
  file:seek("set", 0)
  local block = size and ffi.C.malloc(math.max(1, size))
  if block == nil then
    file:close()
    return nil, name .. ": " .. (err or "not enough memory")
  end
  local bytes = ffi.gc(ffi.cast("uint8_t *", block), ffi.C.free)
  local count = tonumber(ffi.C.fread(bytes, 1, size, file))
  file:close()
  if count < size then
    return nil, name .. ": the file changed while it was read"
  end
  return bytes, count
end

--- Frees the bytes of a large file now. Lua does not know their size, and can wait for
-- long before it does. Nothing may read them any more.
function _M.free(bytes)
  ffi.C.free(ffi.gc(bytes, nil))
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
