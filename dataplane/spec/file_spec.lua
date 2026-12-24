local ffi = require "ffi"
local file = require "soaig.file"

describe("file", function()
  it("returns the content", function()
    local name = helpers.write("one\ntwo\n")
    assert.equal("one\ntwo\n", file.read(name))
    os.remove(name)
  end)

  it("tells whether a file is there", function()
    local name = helpers.write("one")
    assert.is_true(file.exists(name))
    os.remove(name)
    assert.is_false(file.exists(name))
  end)

  it("says why a file cannot be read", function()
    local content, err = file.read("/none")
    assert.is_nil(content)
    assert.matches("No such file", err)
    content, err = file.read("/tmp")
    assert.is_nil(content)
    assert.matches("Is a directory", err)
  end)

  it("loads a large file outside of the memory of Lua", function()
    local content = ("0123456789"):rep(400000)
    local name = helpers.write(content)
    collectgarbage()
    collectgarbage("stop")
    local before = collectgarbage("count")
    local bytes, size = file.load(name)
    local kilobytes = collectgarbage("count") - before
    collectgarbage("restart")
    assert.is_true(kilobytes < 100)
    assert.equal(#content, size)
    assert.is_true(content == ffi.string(bytes, size))
    os.remove(name)
  end)

  it("frees a large file only once", function()
    local name = helpers.write("content")
    file.free((file.load(name)))
    collectgarbage()
    os.remove(name)
  end)

  it("says why a large file cannot be loaded", function()
    local bytes, err = file.load("/none")
    assert.is_nil(bytes)
    assert.matches("No such file", err)
    bytes, err = file.load("/tmp")
    assert.is_nil(bytes)
    assert.matches("^/tmp: ", err)
    local name = helpers.write("")
    assert.equal(0, select(2, file.load(name)))
    os.remove(name)
  end)

  it("refuses a large file that is shorter than announced", function()
    -- The kernel announces 4096 bytes for this file, and gives a few.
    local name = "/sys/devices/system/cpu/online"
    local bytes, err = file.load(name)
    assert.is_nil(bytes)
    assert.equal(name .. ": the file changed while it was read", err)
  end)

  it("notices a change of the size or of the end of a large file", function()
    local signatures = {}
    for _, content in ipairs({ "", "a", ("a"):rep(9000), ("a"):rep(9001), ("a"):rep(9000) .. "b" }) do
      local name = helpers.write(content)
      local signature = file.signature(name)
      assert.is_nil(signatures[signature])
      assert.equal(signature, file.signature(name))
      signatures[signature] = true
      os.remove(name)
    end
    local signature, err = file.signature("/none")
    assert.is_nil(signature)
    assert.matches("No such file", err)
    assert.is_nil((file.signature("/tmp")))
  end)

  it("finds files by pattern", function()
    local name = helpers.write("")
    assert.same({ name }, file.glob(name .. "*"))
    assert.same({}, file.glob("/none/*"))
    os.remove(name)
  end)
end)
