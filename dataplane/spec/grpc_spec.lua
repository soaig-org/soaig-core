local grpc = require "soaig.grpc"

describe("grpc", function()
  after_each(helpers.reset)

  local function call(options)
    options = options or {}
    options.http_version = options.http_version or 2
    options.var = options.var or { http_content_type = "application/grpc" }
    return helpers.request(options)
  end

  it("recognizes a call", function()
    local function is_call(content_type, version)
      call({ var = { http_content_type = content_type }, http_version = version })
      return grpc.is_call()
    end
    for _, content_type in ipairs({ "application/grpc", "application/grpc+proto", "application/grpc; charset=utf-8" }) do
      assert.is_true(is_call(content_type))
    end
    assert.is_false(is_call(nil))
    assert.is_false(is_call("application/json"))
    assert.is_false(is_call("application/grpc-web+proto"))
    assert.is_false(is_call("application/grpc", 1.1))
  end)

  it("writes the errors of the protocol", function()
    local request = call()
    grpc.set_error(429, "100 % used, r\195\169essayez")
    assert.equal(200, request.status)
    assert.same({
      ["Content-Type"] = "application/grpc", ["Content-Length"] = 0,
      ["grpc-status"] = 8, ["grpc-message"] = "100 %25 used, r%C3%A9essayez",
    }, request.header)
    request = call()
    grpc.set_error(418)
    assert.equal(2, request.header["grpc-status"])
    assert.is_nil(request.header["grpc-message"])
  end)

  it("reads the outcome", function()
    local function outcome(var)
      call({ var = var })
      return { grpc.outcome() }
    end
    assert.same({ 0, 200 }, outcome({ upstream_trailer_grpc_status = "0" }))
    assert.same({ 14, 503 }, outcome({ sent_http_grpc_status = "14" }))
    assert.same({ 99, 500 }, outcome({ sent_http_grpc_status = "99" }))
    assert.same({}, outcome({}))
    call({ var = { sent_http_grpc_status = "8" } })
    grpc.set_error(413, "Too large.")
    assert.same({ 8, 413 }, { grpc.outcome() })
  end)

  it("keeps the context of a request that changes location", function()
    local request, ctx = call({ var = { request_id = "a" } }), {}
    grpc.proxy(ctx)
    assert.equal("@grpc", request.moved_to)
    call({ var = { request_id = "b" } })
    grpc.resume()
    assert.is_nil(ngx.ctx.soaig)
    call({ var = { request_id = "a" } })
    grpc.resume()
    assert.equal(ctx, ngx.ctx.soaig)
    ngx.ctx.soaig = nil
    grpc.resume()
    assert.is_nil(ngx.ctx.soaig)
  end)
end)
