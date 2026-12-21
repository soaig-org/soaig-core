local acl = require "plugins.acl.handler"

describe("acl", function()
  after_each(helpers.reset)

  local function call(conf, groups)
    local consumer = groups and { id = "c1", name = "app", groups = groups }
    local request = helpers.context({ consumer = consumer })
    acl.access(conf)
    return request.exited
  end

  it("requires a consumer", function()
    assert.equal(403, call({ deny = { "x" } }))
  end)

  it("lets allowed groups pass", function()
    assert.is_nil(call({ allow = { "a", "b" } }, { "b" }))
    assert.equal(403, call({ allow = { "a" } }, { "b" }))
    assert.equal(403, call({ allow = { "a" } }, {}))
  end)

  it("refuses denied groups first", function()
    assert.is_nil(call({ deny = { "bad" } }, { "good" }))
    assert.equal(403, call({ deny = { "bad" }, allow = { "good" } }, { "good", "bad" }))
  end)
end)
