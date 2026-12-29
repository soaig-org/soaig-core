local cors = require "plugins.cors.handler"

describe("cors", function()
  after_each(helpers.reset)

  local function call(config, headers, method)
    config.methods = { "GET", "POST" }
    config.max_age = 600
    local conf = cors.prepare(config)
    local request = helpers.context({ headers = headers, method = method })
    cors.access(conf)
    cors.header_filter(conf)
    return request.header, request.exited
  end

  local preflight = { ["Origin"] = "https://app.com", ["Access-Control-Request-Method"] = "POST", ["Access-Control-Request-Headers"] = "x-a" }

  it("answers an allowed preflight", function()
    local header, status = call({ origins = { "https://app.com" }, credentials = true }, preflight, "OPTIONS")
    assert.equal(204, status)
    assert.same({
      ["Access-Control-Allow-Origin"] = "https://app.com", ["Access-Control-Allow-Credentials"] = "true",
      ["Access-Control-Allow-Methods"] = "GET, POST", ["Access-Control-Allow-Headers"] = "x-a",
      ["Access-Control-Max-Age"] = 600, Vary = "Origin",
    }, header)
  end)

  it("gives no permission to another origin", function()
    local header, status = call({ origins = { "https://other.com" } }, preflight, "OPTIONS")
    assert.equal(204, status)
    assert.same({ Vary = "Origin" }, header)
  end)

  it("adds headers to normal responses", function()
    local header, status = call({ origins = { "*" }, exposed_headers = { "X-A", "X-B" }, headers = { "X-C" } }, { Origin = "https://app.com" })
    assert.is_nil(status)
    assert.same({ ["Access-Control-Allow-Origin"] = "*", ["Access-Control-Expose-Headers"] = "X-A, X-B" }, header)
  end)

  it("ignores requests that are not cross-origin", function()
    assert.same({}, (call({ origins = { "*" } }, {})))
    local _, status = call({ origins = { "*" } }, {}, "OPTIONS")
    assert.is_nil(status)
  end)

  it("decides alone, whatever the service answers", function()
    local conf = cors.prepare({ origins = { "https://app.com" }, methods = { "GET" }, credentials = false })
    local function answer(origin)
      local request = helpers.context({ headers = { Origin = origin } })
      request.header["Access-Control-Allow-Origin"] = "*"
      request.header["Access-Control-Allow-Credentials"] = "true"
      cors.header_filter(conf)
      return request.header
    end
    assert.same({ Vary = "Origin" }, answer("https://other.com"))
    assert.same({ Vary = "Origin", ["Access-Control-Allow-Origin"] = "https://app.com" }, answer("https://app.com"))
  end)
end)
