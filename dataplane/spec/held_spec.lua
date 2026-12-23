describe("held", function()
  local held = require "soaig.held"
  local soaig = require "soaig"

  after_each(helpers.reset)

  local function call(options)
    options = options or {}
    options.var = options.var or { request_id = "id" }
    local request = helpers.context(options)
    soaig.response.hold(options.change or function() end, options.max_size or 10)
    return request, request.ctx.soaig
  end

  it("asks the service for bytes that it can change", function()
    local request, ctx = call({ headers = {
      ["Accept-Encoding"] = "gzip", Range = "bytes=0-1", ["If-Range"] = "a", Upgrade = "websocket", Accept = "*/*",
    } })
    assert.same({ Accept = "*/*" }, request.request_headers)
    soaig.response.hold(function() end, 5)
    assert.equal(2, #ctx.held.changes)
    assert.equal(5, ctx.held.max_size)
  end)

  it("keeps the context of a request that changes location", function()
    local request, ctx = call()
    held.start(ctx)
    assert.equal("@held", request.moved_to)
    request.ctx.soaig = nil
    held.resume()
    assert.equal(ctx, request.ctx.soaig)
    held.resume()
    assert.is_nil(request.ctx.soaig)
  end)

  describe("start of the answer", function()
    local function start(header, options)
      local request, ctx = call(options)
      request.header, request.var.upstream_addr = header, "10.0.0.1:80"
      held.header_filter(ctx, true)
      assert.equal("10.0.0.1:80", request.var.soaig_held_upstream)
      return ctx.held.problem, request.exited
    end

    it("accepts a document", function()
      assert.is_nil(start({}))
      assert.is_nil(start({ ["Content-Type"] = "application/json; charset=utf-8", ["Content-Length"] = "10" }))
      assert.is_nil(start({ ["Content-Length"] = "11" }, { method = "HEAD" }))
    end)

    it("stops a stream and a document that is too large", function()
      assert.same({ "stream", ngx.ERROR }, { start({ ["Content-Type"] = "Text/Event-Stream; charset=utf-8" }) })
      assert.same({ "stream", ngx.ERROR }, { start({ ["Content-Type"] = "application/x-ndjson" }) })
      assert.same({ "size", ngx.ERROR }, { start({ ["Content-Length"] = "11" }) })
    end)
  end)

  it("stops keeping an answer without length that becomes too large", function()
    local request, ctx = call({ max_size = 5 })
    request.arg = { "12345", false }
    held.body_filter(ctx)
    assert.equal("12345", request.arg[1])
    assert.is_nil(request.var.soaig_held_duration)
    request.var.upstream_response_time = "0.020"
    request.arg = { "6", true }
    held.body_filter(ctx)
    assert.is_nil(request.arg[1])
    assert.equal("size", ctx.held.problem)
    assert.equal("0.020", request.var.soaig_held_duration)
  end)

  it("calls the service with the same request", function()
    local request, ctx = call({ method = "POST" })
    local where, options
    request.location = { capture = function(location, given)
      where, options = location, given
      ctx.held.answered = true
      return { status = 201, header = { A = "1" }, body = "b" }
    end }
    assert.same({ status = 201, headers = { A = "1" }, body = "b" }, held.call(ctx))
    assert.equal("/.soaig/held", where)
    assert.equal(ngx.HTTP_POST, options.method)
    assert.equal(request.ctx, options.ctx)
    request.location.capture = function() return { status = 200, header = {}, body = "", truncated = true } end
    assert.same({ nil, "cut" }, { held.call(ctx) })
    ngx.req.set_method("HEAD")
    assert.equal("", held.call(ctx).body)
    ctx.held.problem = "size"
    assert.same({ nil, "size" }, { held.call(ctx) })
  end)

  describe("answer", function()
    local function send(answer, options)
      local request, ctx = call(options)
      held.send(ctx, answer)
      return request
    end

    it("goes through each change, then to the client", function()
      local request = send(
        { status = 201, headers = { ["content-length"] = "1", Connection = "close", ["Set-Cookie"] = { "a", "b" } }, body = "1" },
        { change = function(answer) answer.body = answer.body .. "2" end }
      )
      assert.equal(201, request.status)
      assert.same({ ["Content-Length"] = 2, ["Set-Cookie"] = { "a", "b" } }, request.header)
      assert.equal("12", request.body())
    end)

    it("has no length without a body", function()
      assert.same({}, send({ status = 200, headers = { ["Content-Length"] = "9" }, body = "" }, { method = "HEAD" }).header)
      assert.same({}, send({ status = 304, headers = {}, body = "" }).header)
    end)

    it("is replaced by the refusal of a plugin", function()
      local request = send({ status = 200, headers = { A = "1" }, body = "secret" }, {
        change = function() soaig.response.error(502, "failed", "No.") end,
      })
      assert.equal(502, request.exited)
      assert.is_nil(request.header.A)
      assert.is_nil(request.body():find("secret", 1, true))
    end)
  end)
end)
