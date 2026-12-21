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

  it("leaves alone what is not configured", function()
    local request = helpers.context({ headers = { A = "1" }, args = { a = "1" } })
    plugin.access({})
    assert.same({ A = "1" }, request.request_headers)
    assert.same({ a = "1" }, ngx.req.get_uri_args())
  end)
end)
