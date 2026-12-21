local plugin = require "plugins.ip-restriction.handler"

describe("ip-restriction", function()
  after_each(helpers.reset)

  local function call(config, address)
    local request = helpers.context({ var = { remote_addr = address } })
    plugin.access(assert(plugin.prepare(config)))
    return request.exited
  end

  it("allows listed addresses only", function()
    local config = { allow = { "192.0.2.7", "10.0.0.0/8", "172.16.0.0/12", "2001:db8::/33" } }
    for _, address in ipairs({ "192.0.2.7", "10.255.0.1", "172.31.255.255", "2001:db8:7fff::1", "::ffff:10.0.0.1" }) do
      assert.is_nil(call(config, address), address)
    end
    for _, address in ipairs({ "192.0.2.8", "11.0.0.1", "172.32.0.0", "2001:db8:8000::1", "::a00:1", "unix:" }) do
      assert.equal(403, call(config, address), address)
    end
  end)

  it("refuses denied addresses first", function()
    local config = { allow = { "10.0.0.0/8" }, deny = { "10.1.0.0/16" } }
    assert.is_nil(call(config, "10.2.0.1"))
    assert.equal(403, call(config, "10.1.0.1"))
    assert.is_nil(call({ deny = { "10.1.0.0/16" } }, "192.0.2.1"))
    assert.equal(403, call({ deny = { "0.0.0.0/0" } }, "192.0.2.1"))
  end)

  it("rejects an invalid address", function()
    local prepared, err = plugin.prepare({ allow = { "localhost" } })
    assert.is_nil(prepared)
    assert.equal("invalid address localhost", err)
  end)
end)
