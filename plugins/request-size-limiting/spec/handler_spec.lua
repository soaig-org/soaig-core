local plugin = require "plugins.request-size-limiting.handler"

describe("request-size-limiting", function()
  after_each(helpers.reset)

  local function call(options)
    local request = helpers.context(options)
    plugin.access({ max_bytes = 10 })
    return request.exited
  end

  it("refuses bodies above the limit", function()
    assert.is_nil(call({}))
    assert.is_nil(call({ var = { http_content_length = "10" } }))
    assert.equal(413, call({ var = { http_content_length = "11" } }))
  end)

  it("asks for a length when it cannot be known", function()
    assert.equal(411, call({ http_version = 2, read_body = function() error("unknown length") end }))
  end)
end)
