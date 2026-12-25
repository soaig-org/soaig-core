local ffi = require "ffi"
local file = require "plugins.geoip.file"

describe("geoip file", function()
  it("tells whether a file is there", function()
    local name = helpers.write("one")
    assert.is_true(file.exists(name))
    os.remove(name)
    assert.is_false(file.exists(name))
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
end)
