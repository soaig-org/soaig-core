describe("engines", function()
  local engines = require "soaig.engines"

  --- What soaig-engines would read, as a table of the folders by identifier.
  local function applied()
    local name = helpers.write("")
    engines.apply(name)
    local file = assert(io.open(name))
    local line = file:read("*a")
    file:close()
    os.remove(name)
    assert.equal("\n", line:sub(-1))
    local folders = {}
    for id, folder in line:gmatch("(%S+) (%S+)") do
      folders[id] = folder
    end
    return folders
  end

  before_each(engines.reset)
  after_each(engines.reset)

  it("lists the programs of a configuration once", function()
    local socket = engines.want("waf", "1.0.0", "/plugins/waf")
    assert.equal(socket, engines.want("waf", "1.0.0", "/plugins/waf"))
    engines.want("mapper", "2.0.0", "/plugins/mapper")
    local folders = applied()
    assert.equal("/plugins/waf", folders[socket:match("^/tmp/soaig/(waf%-1%.0%.0%-%x+)%.sock$")])
    local count = 0
    for _ in pairs(folders) do
      count = count + 1
    end
    assert.equal(2, count)
  end)

  it("tells the program of a package from the one of the image, for the same version", function()
    local bundled = engines.want("waf", "1.0.0", "/opt/soaig/plugins/waf")
    assert.not_equal(bundled, engines.want("waf", "1.0.0", "/var/lib/soaig/plugins/waf-1.0.0"))
  end)

  it("forgets the ones of the previous configuration", function()
    engines.want("waf", "1.0.0", "/plugins/waf")
    engines.reset()
    assert.same({}, applied())
  end)

  it("does nothing out of the image", function()
    assert.has_no.errors(function() engines.apply("/none/engines") end)
  end)
end)

describe("soaig.start_engine", function()
  it("asks for the program in the folder of the plugin", function()
    local engines, plugins = require "soaig.engines", require "soaig.plugins"
    stub(plugins, "folder", "/plugins/waf")
    stub(engines, "want", "/tmp/waf.sock")
    assert.equal("/tmp/waf.sock", require("soaig").start_engine({ name = "waf", version = "1.0.0" }))
    assert.stub(engines.want).was_called_with("waf", "1.0.0", "/plugins/waf")
    plugins.folder:revert()
    engines.want:revert()
  end)
end)
