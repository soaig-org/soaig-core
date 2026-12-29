local cjson = require "cjson.safe"
local plugin = require "plugins.fluent-bit.handler"
local soaig = require "soaig"

describe("fluent-bit", function()
  local posted

  before_each(function()
    posted = nil
    stub(soaig.http, "post", function(url, headers, body)
      posted = { url = url, headers = headers, body = body }
      return true
    end)
  end)
  after_each(function()
    soaig.http.post:revert()
    helpers.reset()
  end)

  local function prepare(options)
    options = options or {}
    return plugin.prepare({
      url = "http://fluent-bit:9880/soaig", headers = options.headers or {}, hide = options.hide or {},
      include = options.include,
      max_body_bytes = options.max_body_bytes or 100, batch_size = 10, flush_interval = 1,
    })
  end

  --- Runs the phases of a request, and leaves its entry in the queue.
  local function serve(conf, options)
    options.var = options.var or {}
    options.var.http_content_length = tostring(#(options.body or ""))
    local request = helpers.context(options)
    plugin.access(conf)
    for _, chunk in ipairs(options.chunks or {}) do
      request.arg[1] = chunk
      plugin.body_filter(conf)
    end
    plugin.log(conf)
    return request
  end

  local function entry_of(conf, options)
    local request = serve(conf, options)
    request.timer.callback(false, unpack(request.timer.arguments))
    return cjson.decode(posted.body)[1]
  end

  it("sends the request and the response", function()
    local entry = entry_of(prepare({ headers = { ["X-Site"] = "paris" } }), {
      method = "POST", path = "/orders", status = 201, body = '{"id":1}', chunks = { '{"ok":', "", "true}" },
      headers = { Accept = "text/html" }, args = { page = "2", all = true },
      response_headers = { Vary = { "A", "B" } }, var = { request_time = "0.010" },
    })
    assert.equal("http://fluent-bit:9880/soaig", posted.url)
    assert.same({ ["Content-Type"] = "application/json", ["X-Site"] = "paris" }, posted.headers)
    assert.equal("POST", entry.method)
    assert.equal("/orders", entry.path)
    assert.equal(201, entry.status)
    assert.equal(0.01, entry.duration)
    assert.same({ headers = { accept = "text/html" }, query = { page = "2", all = true }, body = '{"id":1}' }, entry.request)
    assert.same({ headers = { vary = { "A", "B" } }, body = '{"ok":true}' }, entry.response)
  end)

  it("hides secrets", function()
    local entry = entry_of(prepare({ hide = { "X-Session", "Code" } }), {
      headers = { Authorization = "secret", Cookie = "secret", ["x-session"] = "secret", Accept = "*/*" },
      args = { TOKEN = "secret", code = { "secret", "secret" }, page = "1" },
      response_headers = { ["Set-Cookie"] = { "secret", "secret" } },
    })
    assert.is_nil(posted.body:find("secret", 1, true))
    assert.equal("[hidden]", entry.request.headers.authorization)
    assert.equal("[hidden]", entry.request.headers["x-session"])
    assert.equal("*/*", entry.request.headers.accept)
    assert.same({ TOKEN = "[hidden]", code = "[hidden]", page = "1" }, entry.request.query)
    assert.equal("[hidden]", entry.response.headers["set-cookie"])
  end)

  it("cuts long bodies between two characters", function()
    local entry = entry_of(prepare({ max_body_bytes = 4 }), { body = "abcé", chunks = { "abc", "def", "ghi" } })
    assert.same({ headers = {}, query = {}, body = "abc", body_truncated = true }, entry.request)
    assert.same({ headers = {}, body = "abcd", body_truncated = true }, entry.response)
  end)

  it("keeps a body that has exactly the longest size", function()
    local entry = entry_of(prepare({ max_body_bytes = 4 }), { body = "abcd", chunks = { "ab", "cd", "" } })
    assert.same({ headers = {}, query = {}, body = "abcd" }, entry.request)
    assert.same({ headers = {}, body = "abcd" }, entry.response)
  end)

  it("encodes bodies that are not text", function()
    local entry = entry_of(prepare(), { body = "\255\0", chunks = { "\31\139" } })
    assert.same({ "/wA=", "base64" }, { entry.request.body, entry.request.body_encoding })
    assert.same({ "H4s=", "base64" }, { entry.response.body, entry.response.body_encoding })
  end)

  it("sends no body when there is none, or when it is not wanted", function()
    local entry = entry_of(prepare(), {})
    assert.is_nil(entry.request.body)
    assert.is_nil(entry.response.body)
    entry = entry_of(prepare({ max_body_bytes = 0 }), { body = "secret", chunks = { "secret" } })
    assert.is_nil(posted.body:find("secret", 1, true))
    assert.is_nil(entry.request.body_truncated)
  end)

  it("only sends what is chosen", function()
    local exchange = {
      body = "question", chunks = { "answer" }, args = { page = "2" },
      headers = { Accept = "*/*" }, response_headers = { Vary = "A" },
    }
    local function sent(...)
      local entry = entry_of(prepare({ include = { ... } }), exchange)
      assert.equal(200, entry.status)
      return { entry.request, entry.response }
    end
    assert.same({ {}, {} }, sent())
    assert.same({ { headers = { accept = "*/*" } }, {} }, sent("request_headers"))
    assert.same({ { query = { page = "2" } }, {} }, sent("query_parameters"))
    assert.same({ { body = "question" }, {} }, sent("request_body"))
    assert.same({ {}, { headers = { vary = "A" } } }, sent("response_headers"))
    assert.same({ {}, { body = "answer" } }, sent("response_body"))
  end)

  it("does not read a body that is not chosen", function()
    local read = spy.on(soaig.request, "body")
    serve(prepare({ include = { "request_headers" } }), { body = "question", chunks = { "answer" } })
    read:revert()
    assert.spy(read).was_not.called()
    assert.is_nil(soaig.state("fluent-bit").chunks)
  end)

  it("sends several entries together", function()
    local conf = prepare()
    local first = serve(conf, { path = "/a" })
    serve(conf, { path = "/b" })
    first.timer.callback(false, unpack(first.timer.arguments))
    local entries = cjson.decode(posted.body)
    assert.same({ "/a", "/b" }, { entries[1].path, entries[2].path })
  end)

  it("hides what another plugin marked as a secret", function()
    local conf = prepare()
    local request = helpers.context({ headers = { ["X-Shop-Token"] = "secret" }, args = { sig = "secret" } })
    soaig.request.mark_secret("X-Shop-Token")
    soaig.request.mark_secret("sig")
    plugin.log(conf)
    request.timer.callback(false, unpack(request.timer.arguments))
    assert.is_nil(posted.body:find("secret", 1, true))
  end)
end)
