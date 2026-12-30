--- Compresses texts by parts, with the libraries of gzip, Brotli and Zstandard. A library is
-- only loaded once a configuration names its encoding.
local ffi = require "ffi"

ffi.cdef [[
typedef struct {
  const uint8_t *next_in; unsigned int avail_in; unsigned long total_in;
  uint8_t *next_out; unsigned int avail_out; unsigned long total_out;
  const char *msg; void *state; void *zalloc; void *zfree; void *opaque;
  int data_type; unsigned long adler; unsigned long reserved;
} soaig_z_stream;
int deflateInit2_(soaig_z_stream *stream, int level, int method, int window, int memory, int strategy,
  const char *version, int size);
int deflate(soaig_z_stream *stream, int flush);
int deflateEnd(soaig_z_stream *stream);
const char *zlibVersion(void);

typedef struct BrotliEncoderStateStruct BrotliEncoderState;
BrotliEncoderState *BrotliEncoderCreateInstance(void *alloc, void *free, void *opaque);
int BrotliEncoderSetParameter(BrotliEncoderState *state, int name, uint32_t value);
int BrotliEncoderCompressStream(BrotliEncoderState *state, int operation, size_t *avail_in, const uint8_t **next_in,
  size_t *avail_out, uint8_t **next_out, size_t *total_out);
int BrotliEncoderHasMoreOutput(BrotliEncoderState *state);
void BrotliEncoderDestroyInstance(BrotliEncoderState *state);

typedef struct ZSTD_CCtx_s ZSTD_CCtx;
typedef struct { const void *src; size_t size; size_t pos; } ZSTD_inBuffer;
typedef struct { void *dst; size_t size; size_t pos; } ZSTD_outBuffer;
ZSTD_CCtx *ZSTD_createCCtx(void);
size_t ZSTD_CCtx_setParameter(ZSTD_CCtx *context, int name, int value);
size_t ZSTD_compressStream2(ZSTD_CCtx *context, ZSTD_outBuffer *output, ZSTD_inBuffer *input, int operation);
unsigned ZSTD_isError(size_t code);
size_t ZSTD_freeCCtx(ZSTD_CCtx *context);
]]

local _M = {}

-- What follows a part of the text. PART lets the library wait for more, which compresses
-- better, FLUSH gives everything to the client now, and LAST ends the text.
_M.PART, _M.FLUSH, _M.LAST = 0, 1, 2

-- How far back the libraries look for a repetition, as a power of 2: 256 KB. Their own
-- choice takes several megabytes for each answer in progress.
local WINDOW = 18

-- Each worker compresses one part at a time.
local ROOM = 32768
local room = ffi.new("uint8_t[?]", ROOM)

local gzip = {
  library = "libz.so.1",
  levels = { fast = 1, balanced = 5, small = 9 },
}

local Z_FLUSHES = { [_M.PART] = 0, [_M.FLUSH] = 2, [_M.LAST] = 4 }
local Z_DEFLATED, Z_BUF_ERROR = 8, -5
-- The largest window, 32 KB, with the header of gzip.
local Z_WINDOW, Z_MEMORY = 15 + 16, 8

function gzip.open(z, level)
  local stream = ffi.new("soaig_z_stream")
  if z.deflateInit2_(stream, level, Z_DEFLATED, Z_WINDOW, Z_MEMORY, 0, z.zlibVersion(), ffi.sizeof(stream)) ~= 0 then
    return nil
  end
  return ffi.gc(stream, z.deflateEnd)
end

function gzip.write(z, stream, text, after, add)
  stream.next_in, stream.avail_in = text, #text
  repeat
    stream.next_out, stream.avail_out = room, ROOM
    local code = z.deflate(stream, Z_FLUSHES[after])
    if code < 0 and code ~= Z_BUF_ERROR then
      return false
    end
    add(ROOM - stream.avail_out)
  until stream.avail_out > 0
  return true
end

function gzip.close(z, stream)
  z.deflateEnd(stream)
end

local brotli = {
  library = "libbrotlienc.so.1",
  levels = { fast = 1, balanced = 4, small = 5 },
}

local BROTLI_QUALITY, BROTLI_WINDOW = 1, 2
local avail_in, avail_out = ffi.new("size_t[1]"), ffi.new("size_t[1]")
local next_in, next_out = ffi.new("const uint8_t *[1]"), ffi.new("uint8_t *[1]")

function brotli.open(b, level)
  local state = b.BrotliEncoderCreateInstance(nil, nil, nil)
  if state == nil then
    return nil
  end
  b.BrotliEncoderSetParameter(state, BROTLI_QUALITY, level)
  b.BrotliEncoderSetParameter(state, BROTLI_WINDOW, WINDOW)
  return ffi.gc(state, b.BrotliEncoderDestroyInstance)
end

function brotli.write(b, state, text, after, add)
  avail_in[0], next_in[0] = #text, text
  repeat
    avail_out[0], next_out[0] = ROOM, room
    if b.BrotliEncoderCompressStream(state, after, avail_in, next_in, avail_out, next_out, nil) == 0 then
      return false
    end
    add(ROOM - tonumber(avail_out[0]))
  until avail_in[0] == 0 and b.BrotliEncoderHasMoreOutput(state) == 0
  return true
end

function brotli.close(b, state)
  b.BrotliEncoderDestroyInstance(state)
end

local zstd = {
  library = "libzstd.so.1",
  levels = { fast = 1, balanced = 2, small = 6 },
}

local ZSTD_LEVEL, ZSTD_WINDOW = 100, 101
local input, output = ffi.new("ZSTD_inBuffer"), ffi.new("ZSTD_outBuffer")

function zstd.open(z, level)
  local context = z.ZSTD_createCCtx()
  if context == nil then
    return nil
  end
  z.ZSTD_CCtx_setParameter(context, ZSTD_LEVEL, level)
  z.ZSTD_CCtx_setParameter(context, ZSTD_WINDOW, WINDOW)
  return ffi.gc(context, z.ZSTD_freeCCtx)
end

function zstd.write(z, context, text, after, add)
  input.src, input.size, input.pos = text, #text, 0
  repeat
    output.dst, output.size, output.pos = room, ROOM, 0
    local left = z.ZSTD_compressStream2(context, output, input, after)
    if z.ZSTD_isError(left) ~= 0 then
      return false
    end
    add(tonumber(output.pos))
  until input.pos == input.size and (after == _M.PART or left == 0)
  return true
end

function zstd.close(z, context)
  z.ZSTD_freeCCtx(context)
end

-- The package of the plugin brings the libraries that the image does not have.
local folder

--- Tells where the package is.
function _M.init(plugin_folder)
  folder = plugin_folder .. "/lib/"
end

--- Loads a library of the package, or else of the image. Returns nil and why.
local function load(library)
  local found, loaded = pcall(ffi.load, folder .. library)
  if found then
    return loaded
  end
  local reason = loaded
  found, loaded = pcall(ffi.load, library)
  if not found then
    return nil, reason
  end
  return loaded
end

local ENCODINGS = { gzip = gzip, br = brotli, zstd = zstd }

local Encoder = {}
Encoder.__index = Encoder

--- Prepares an encoding, "gzip", "br" or "zstd", with a level, "fast", "balanced" or
-- "small". Returns nil and a message when its library is missing.
function _M.prepare(name, level)
  local encoding = ENCODINGS[name]
  local library, reason = load(encoding.library)
  if not library then
    return nil, "the encoding " .. name .. " needs " .. encoding.library .. ", which does not load: " .. reason
  end
  return { name = name, encoding = encoding, library = library, level = encoding.levels[level] }
end

--- Starts a text. Returns nil when there is no memory left.
function _M.open(prepared)
  local state = prepared.encoding.open(prepared.library, prepared.level)
  return state and setmetatable({ encoding = prepared.encoding, library = prepared.library, state = state }, Encoder)
end

--- Compresses a part. Returns what the client can receive now, which may be empty, or nil
-- when the library fails.
function Encoder:write(text, after)
  local pieces = {}
  local done = self.encoding.write(self.library, self.state, text, after, function(size)
    pieces[#pieces + 1] = ffi.string(room, size)
  end)
  return done and table.concat(pieces) or nil
end

--- Gives back the memory, without waiting for the garbage collector: it does not see how
-- much the libraries take.
function Encoder:close()
  if self.state then
    self.encoding.close(self.library, ffi.gc(self.state, nil))
    self.state = nil
  end
end

return _M
