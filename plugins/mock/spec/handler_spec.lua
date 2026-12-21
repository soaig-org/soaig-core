local mock = require "plugins.mock.handler"

describe("mock", function()
  after_each(helpers.reset)

  -- The defaults are those of schema.json, which the control plane fills in.
  local function call(config)
    local slept
    local request = helpers.context({ sleep = function(seconds) slept = seconds end })
    mock.access(mock.prepare({
      status = config.status or 200, headers = config.headers or {}, body = config.body, delay = config.delay or 0,
    }))
    return request, slept
  end

  it("sends the body as JSON by default", function()
    local request = call({ status = 201, body = '{"items": []}', headers = { ["X-Total"] = "0" } })
    assert.equal(201, request.exited)
    assert.equal('{"items": []}\n', request.body())
    assert.same({
      ["Content-Type"] = "application/json; charset=utf-8", ["Content-Length"] = 14, ["X-Total"] = "0",
    }, request.header)
  end)

  it("keeps the content type of the configuration, whatever its case", function()
    local request = call({ body = "<order/>", headers = { ["content-type"] = "application/xml" } })
    assert.same({ ["content-type"] = "application/xml", ["Content-Length"] = 9 }, request.header)
  end)

  it("ends the body with one line break", function()
    assert.equal("a\n\n", call({ body = "a\n\n" }).body())
    assert.equal("a\n", call({ body = "a\n" }).body())
  end)

  it("answers without body", function()
    local request = call({ status = 503 })
    assert.equal(503, request.exited)
    assert.equal("", request.body())
    assert.same({ ["Content-Length"] = 0 }, request.header)
  end)

  it("waits only when a delay is set", function()
    assert.is_nil(select(2, call({})))
    assert.equal(0.25, select(2, call({ delay = 250 })))
  end)
end)
