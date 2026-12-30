local compression = require "plugins.compression.handler"
local encoders = require "plugins.compression.encoders"

compression.init("marketplace/plugins/compression")

describe("compression", function()
  after_each(helpers.reset)

  local JSON = { ["Content-Type"] = "application/json; charset=utf-8", ["Content-Length"] = "2000" }

  -- The defaults are those of schema.json, which the control plane fills in.
  local function prepare(options)
    local config = {
      encodings = { "zstd", "br", "gzip" }, level = "balanced", types = { "application/json", "+json", "text/event-stream" },
      min_bytes = 1024, with_cookies = false,
    }
    for name, value in pairs(options or {}) do
      config[name] = value
    end
    return compression.prepare(config)
  end

  local function start(headers, options)
    options = options or {}
    options.response_headers = headers
    options.var = options.var or { http_accept_encoding = "gzip" }
    local request = helpers.context(options)
    compression.header_filter(options.conf or prepare())
    return request, request.ctx.soaig.state and request.ctx.soaig.state.compression or {}
  end

  --- The document above with other headers.
  local function with(headers)
    for name, value in pairs(JSON) do
      headers[name] = headers[name] or value
    end
    return headers
  end

  it("compresses for a client that accepts it", function()
    local request, state = start(with({ ETag = '"1"', ["Accept-Ranges"] = "bytes" }))
    assert.same({ ["Content-Encoding"] = "gzip", Vary = "Accept-Encoding", ETag = 'W/"1"' }, request.header)
    request.arg = { ("a"):rep(1000), false }
    compression.body_filter()
    local first = request.arg[1]
    request.arg = { "", false }
    compression.body_filter()
    assert.is_nil(request.arg[1])
    request.arg = { ("a"):rep(1000), true }
    compression.body_filter()
    assert.equal("\31\139", (first .. request.arg[1]):sub(1, 2))
    assert.is_true(#first + #request.arg[1] < 100)
    compression.log()
    assert.is_nil(state.encoder.state)
  end)

  it("sends each part at once when the service gives no length", function()
    local request = start({ ["Content-Type"] = "text/event-stream" })
    request.arg = { "data: 1\n\n", false }
    compression.body_filter()
    assert.is_true(#request.arg[1] > 9)
    compression.log()
  end)

  it("keeps a weak ETag", function()
    assert.is_nil(start(with({ ETag = 'W/"1"' })).header.ETag)
  end)

  it("leaves these answers alone", function()
    for _, headers in ipairs({
      {}, { ["Content-Type"] = "image/png" }, with({ ["Content-Encoding"] = "br" }), with({ ["Content-Length"] = "1023" }),
      with({ ["Cache-Control"] = { "public", "No-Transform" } }), with({ Digest = "sha-256=a" }),
    }) do
      local request, state = start(headers)
      assert.same({}, request.header)
      assert.is_nil(state.encoder)
      request.arg = { "text", true }
      compression.body_filter()
      compression.log()
      assert.equal("text", request.arg[1])
    end
    for _, status in ipairs({ 101, 204, 206, 304, 404, 500 }) do
      assert.same({}, start(JSON, { status = status }).header)
    end
  end)

  it("tells the caches that another client may receive something else", function()
    local ONLY_VARY = { Vary = "Accept-Encoding" }
    assert.same(ONLY_VARY, start(JSON, { var = {} }).header)
    assert.same(ONLY_VARY, start(JSON, { method = "HEAD" }).header)
    assert.is_nil(start(with({ Vary = "*" })).header.Vary)
    assert.is_nil(start(with({ Vary = { "Origin", "accept-encoding" } })).header.Vary)
  end)

  it("knows a family of types by its end", function()
    assert.equal("gzip", start(with({ ["Content-Type"] = "Application/Problem+JSON" })).header["Content-Encoding"])
    assert.is_nil(start(with({ ["Content-Type"] = "image/svg+xml" })).header["Content-Encoding"])
  end)

  it("does not reveal a secret by the size of an answer", function()
    for _, name in ipairs({ "http_cookie", "http_authorization" }) do
      local var = { http_accept_encoding = "gzip", [name] = "Basic YTpi" }
      assert.same({ Vary = "Accept-Encoding" }, start(JSON, { var = var }).header)
      assert.equal("gzip", start(JSON, { var = var, conf = prepare({ with_cookies = true }) }).header["Content-Encoding"])
    end
    local var = { http_accept_encoding = "gzip", http_authorization = "Bearer a" }
    assert.equal("gzip", start(JSON, { var = var }).header["Content-Encoding"])
  end)

  it("answers without compression when there is no memory left", function()
    stub(encoders, "open").returns(nil)
    local request = start(JSON)
    encoders.open:revert()
    assert.is_nil(request.header["Content-Encoding"])
  end)

  it("cuts the answer when the library fails", function()
    local request, state = start(JSON)
    stub(state.encoder, "write").returns(nil)
    for _, last in ipairs({ false, true }) do
      request.arg = { "text", last }
      compression.body_filter()
      assert.is_nil(request.arg[1])
    end
    assert.equal(1, #request.logs)
    compression.log()
  end)

  it("refuses a configuration that needs a missing library", function()
    stub(encoders, "prepare").returns(nil, "missing")
    local prepared, err = prepare()
    encoders.prepare:revert()
    assert.same({ nil, "missing" }, { prepared, err })
  end)
end)
