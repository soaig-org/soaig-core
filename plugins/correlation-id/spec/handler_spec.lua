local plugin = require "plugins.correlation-id.handler"

describe("correlation-id", function()
  after_each(helpers.reset)

  local function call(conf, sent)
    conf.header_name = "X-Request-ID"
    local request = helpers.context({ headers = { ["X-Request-ID"] = sent }, var = { request_id = "generated" } })
    plugin.access(conf)
    plugin.header_filter(conf)
    return request.request_headers["X-Request-ID"], request.header["X-Request-ID"]
  end

  it("creates an identifier", function()
    assert.same({ "generated", "generated" }, { call({ accept_client_id = true, echo = true }) })
  end)

  it("keeps a well-formed identifier", function()
    assert.same({ "abc-1", "abc-1" }, { call({ accept_client_id = true, echo = true }, "abc-1") })
  end)

  it("replaces the others", function()
    for _, bad in ipairs({ "a b", 'a"b', "", ("x"):rep(129) }) do
      assert.equal("generated", (call({ accept_client_id = true }, bad)))
    end
    assert.equal("generated", (call({ accept_client_id = false }, "abc-1")))
  end)

  it("can stay silent", function()
    assert.is_nil(select(2, call({ echo = false })))
  end)

  it("sends one identifier when the client repeats the header", function()
    assert.same({ "abc-1", "abc-1" }, { call({ accept_client_id = true, echo = true }, { "abc-1", 'a"b' }) })
  end)
end)
