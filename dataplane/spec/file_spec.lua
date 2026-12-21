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
end)
