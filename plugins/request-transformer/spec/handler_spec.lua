local plugin = require "plugins.request-transformer.handler"

describe("request-transformer", function()
  after_each(helpers.reset)

  it("changes headers and query", function()
    local request = helpers.context({ headers = { ["X-Old"] = "1", ["X-A"] = "1" }, args = { old = "1", a = "1", b = "1" } })
    plugin.access({
      headers = { remove = { "x-old" }, set = { ["X-A"] = "2" } },
      query = { remove = { "old" }, set = { a = "2" } },
    })
    assert.same({ ["X-A"] = "2" }, request.request_headers)
    assert.same({ a = "2", b = "1" }, ngx.req.get_uri_args())
  end)

  it("adds to the values that are already there", function()
    local request = helpers.context({ headers = { ["X-One"] = "1", ["X-Many"] = { "1", "2" } } })
    plugin.access({ headers = { remove = {}, set = {}, add = { ["x-one"] = "a", ["X-Many"] = "b", ["X-New"] = "c" } } })
    assert.same({ ["X-One"] = "1,a", ["X-Many"] = "1,2,b", ["X-New"] = "c" }, request.request_headers)
  end)

  it("leaves alone what is not configured", function()
    local request = helpers.context({ headers = { A = "1" }, args = { a = "1" } })
    plugin.access({})
    assert.same({ A = "1" }, request.request_headers)
    assert.same({ a = "1" }, ngx.req.get_uri_args())
  end)
end)
