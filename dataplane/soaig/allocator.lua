--- Helps the memory allocator of the image, the one of musl.
--
-- For each request with TLS, OpenSSL takes a buffer of about 17 KB and gives it back.
-- musl puts seven of them in a group of 128 KB, and returns a group to the system as
-- soon as it is empty. When the groups that already exist happen to be full, each
-- request then maps a group and unmaps it: a fifth of the requests per second is lost.
-- It depends on the number of blocks that the configuration of nginx takes, so any
-- change can bring it. A group that holds one block for ever is never returned, and
-- its other places are ready for the buffers.
local ffi = require "ffi"

local _M = {}

ffi.cdef [[
void *malloc(size_t size);
void free(void *block);
]]

local BUFFER_BYTES = 17000
local BLOCKS = 32
-- Less than the places of a group, so that each group keeps a block.
local KEPT_EVERY = 4

--- Keeps groups with free places for the buffers of TLS, until the worker stops. The
-- blocks are not written, so each worker only grows by about 0.2 MB. The tests give
-- another `library`.
function _M.reserve(library)
  library = library or ffi.C
  local blocks = {}
  for i = 1, BLOCKS do
    blocks[i] = library.malloc(BUFFER_BYTES)
  end
  for i, block in ipairs(blocks) do
    if i % KEPT_EVERY ~= 0 then
      library.free(block)
    end
  end
end

return _M
