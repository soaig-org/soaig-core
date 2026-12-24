local ffi = require "ffi"
local file = require "soaig.file"

describe("file", function()
  it("returns the content", function()
    local name = helpers.write("one\ntwo\n")
    assert.equal("one\ntwo\n", file.read(name))
    os.remove(name)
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
    local before = collectgarbage("count")
    local bytes, size = file.load(name)
    collectgarbage()
    assert.is_true(collectgarbage("count") - before < 200)
    assert.equal(#content, size)
    assert.is_true(content == ffi.string(bytes, size))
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

  it("refuses a large file that becomes shorter while it is read", function()
    local open = io.open
    -- luacheck: push ignore 122
    io.open = function()
      return { seek = function() return 10 end, read = function() end, close = function() end }
    end
    local bytes, err = file.load("name")
    io.open = open
    -- luacheck: pop
    assert.is_nil(bytes)
    assert.equal("name: the file changed while it was read", err)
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
