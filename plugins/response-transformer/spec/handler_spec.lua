local plugin = require "plugins.response-transformer.handler"

describe("response-transformer", function()
  after_each(helpers.reset)

  it("changes headers", function()
    local request = helpers.context()
    request.header = { ["X-Powered-By"] = "php", ["Cache-Control"] = "public" }
    plugin.header_filter({ headers = { remove = { "X-Powered-By" }, set = { ["Cache-Control"] = "no-store" } } })
    assert.same({ ["Cache-Control"] = "no-store" }, request.header)
  end)
end)
