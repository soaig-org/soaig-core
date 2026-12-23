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
