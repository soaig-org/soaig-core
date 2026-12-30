local encoders = require "plugins.compression.encoders"
local ffi = require "ffi"

ffi.cdef [[
int inflateInit2_(soaig_z_stream *stream, int window, const char *version, int size);
int inflate(soaig_z_stream *stream, int flush);
int inflateEnd(soaig_z_stream *stream);
int BrotliDecoderDecompress(size_t size, const uint8_t *text, size_t *room, uint8_t *output);
size_t ZSTD_decompressStream(void *context, ZSTD_outBuffer *output, ZSTD_inBuffer *input);
void *ZSTD_createDCtx(void);
size_t ZSTD_freeDCtx(void *context);
]]

-- Not a package: the libraries are the ones of the system.
local FOLDER = "marketplace/plugins/compression"
encoders.init(FOLDER)

local ROOM = 2 ^ 21
local room = ffi.new("uint8_t[?]", ROOM)

local decoders = {}

function decoders.gzip(text)
  local z, stream = ffi.load("libz.so.1"), ffi.new("soaig_z_stream")
  z.inflateInit2_(stream, 15 + 16, z.zlibVersion(), ffi.sizeof(stream))
  stream.next_in, stream.avail_in, stream.next_out, stream.avail_out = text, #text, room, ROOM
  local code = z.inflate(stream, 2)
  z.inflateEnd(stream)
  return ffi.string(room, ROOM - stream.avail_out), code == 1
end

function decoders.br(text)
  local size = ffi.new("size_t[1]", ROOM)
  local complete = ffi.load("libbrotlidec.so.1").BrotliDecoderDecompress(#text, text, size, room) == 1
  return complete and ffi.string(room, size[0]) or "", complete
end

function decoders.zstd(text)
  local z = ffi.load("libzstd.so.1")
  local context = z.ZSTD_createDCtx()
  local input, output = ffi.new("ZSTD_inBuffer", { text, #text, 0 }), ffi.new("ZSTD_outBuffer", { room, ROOM, 0 })
  local left = z.ZSTD_decompressStream(context, output, input)
  z.ZSTD_freeDCtx(context)
  return ffi.string(room, output.pos), left == 0
end

-- Repeats itself, but not enough to fit in one buffer once compressed.
local function long_text()
  math.randomseed(1)
  local words = {}
  for i = 1, 60000 do
    words[i] = ("%x"):format(math.random(2 ^ 30))
  end
  return table.concat(words, " ")
end

describe("encoders", function()
  local LONG = long_text()

  for _, name in ipairs({ "gzip", "br", "zstd" }) do
    for _, level in ipairs({ "fast", "balanced", "small" }) do
      it("compresses with " .. name .. ", " .. level, function()
        local encoder = encoders.open(assert(encoders.prepare(name, level)))
        local parts = {}
        for start = 1, #LONG, 100000 do
          parts[#parts + 1] = encoder:write(LONG:sub(start, start + 99999), encoders.PART)
        end
        parts[#parts + 1] = encoder:write("", encoders.LAST)
        encoder:close()
        encoder:close()
        local compressed = table.concat(parts)
        assert.is_true(#compressed < #LONG * 0.7)
        assert.same({ LONG, true }, { decoders[name](compressed) })
      end)
    end

    it("compresses an empty text with " .. name, function()
      local encoder = encoders.open(encoders.prepare(name, "fast"))
      assert.same({ "", true }, { decoders[name](encoder:write("", encoders.LAST)) })
      encoder:close()
    end)
  end

  it("gives a part at once when it is asked to", function()
    for _, name in ipairs({ "gzip", "zstd" }) do
      local encoder = encoders.open(encoders.prepare(name, "balanced"))
      local first = encoder:write("first ", encoders.FLUSH)
      assert.same({ "first ", false }, { decoders[name](first) })
      assert.same({ "first second", true }, { decoders[name](first .. encoder:write("second", encoders.LAST)) })
      encoder:close()
    end
    local encoder = encoders.open(encoders.prepare("br", "balanced"))
    assert.is_true(#encoder:write("first ", encoders.FLUSH) > 6)
    encoder:close()
  end)

  it("tells that a library is missing", function()
    stub(ffi, "load").invokes(function(file) error(file .. " not found", 0) end)
    local prepared, err = encoders.prepare("br", "fast")
    ffi.load:revert()
    assert.is_nil(prepared)
    assert.equal("the encoding br needs libbrotlienc.so.1, which does not load: "
      .. FOLDER .. "/lib/libbrotlienc.so.1 not found", err)
  end)

  it("prefers the library of the package", function()
    local asked = {}
    stub(ffi, "load").invokes(function(file)
      asked[#asked + 1] = file
      return {}
    end)
    encoders.prepare("zstd", "fast")
    ffi.load:revert()
    assert.same({ FOLDER .. "/lib/libzstd.so.1" }, asked)
  end)

  -- During an update, the requests in progress keep the previous version.
  it("runs next to another version of itself", function()
    local file = package.searchpath("plugins.compression.encoders", package.path)
    local other = dofile(file)
    other.init(FOLDER)
    for name in pairs(decoders) do
      local before, after = encoders.open(encoders.prepare(name, "fast")), other.open(other.prepare(name, "fast"))
      assert.same({ "old", true }, { decoders[name](before:write("old", encoders.LAST)) })
      assert.same({ "new", true }, { decoders[name](after:write("new", other.LAST)) })
      before:close()
      after:close()
    end
  end)

  -- A library that has no memory left, or that breaks.
  it("survives a failure of the libraries", function()
    local broken = {
      gzip = { zlibVersion = function() return "1" end, deflateInit2_ = function() return -4 end, deflate = function() return -2 end },
      br = { BrotliEncoderCreateInstance = function() end, BrotliEncoderCompressStream = function() return 0 end },
      zstd = {
        ZSTD_createCCtx = function() end, ZSTD_compressStream2 = function() return -1 end,
        ZSTD_isError = function() return 1 end,
      },
    }
    for name, library in pairs(broken) do
      local prepared = encoders.prepare(name, "fast")
      local encoder = encoders.open(prepared)
      prepared.library = library
      assert.is_nil(encoders.open(prepared))
      local works = encoder.library
      encoder.library = library
      assert.is_nil(encoder:write("text", encoders.LAST))
      encoder.library = works
      encoder:close()
    end
  end)
end)
