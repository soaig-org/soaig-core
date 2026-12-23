describe("fallback", function()
  local fallback, activity, real_record, recorded, changes

  before_each(function()
    fallback = helpers.fresh("soaig.fallback")
    activity = require "soaig.activity"
    real_record, recorded, changes = activity.record, {}, {}
    activity.record = function(service, _, status) recorded[#recorded + 1] = service.name .. " " .. status end
  end)
  after_each(function()
    activity.record = real_record
    helpers.reset()
  end)

  local function replacement(name)
    return { service = name, change = function() changes[#changes + 1] = name end }
  end

  local function call(names, options)
    options = options or {}
    options.var = options.var or { request_id = "a" }
    local request = helpers.context(options)
    local ctx = request.ctx.soaig
    ctx.snapshot.service_names = { default = {
      second = { name = "second" }, third = { name = "third" }, calls = { name = "calls", grpc = true },
      off = { name = "off", disabled = true },
    } }
    local list = {}
    for i, name in ipairs(names) do
      list[i] = replacement(name)
    end
    fallback.register(ctx, list)
    return ctx, request
  end

  it("takes each service in turn", function()
    local ctx, request = call({ "second", "third" })
    fallback.watch(ctx)
    assert.equal("@watched", request.moved_to)
    ctx.attempts = 2
    assert.is_true(fallback.advance(ctx, 503))
    assert.equal("second", ctx.service.name)
    assert.is_nil(ctx.attempts)
    assert.is_true(fallback.advance(ctx, 429))
    assert.equal("third", ctx.service.name)
    request.moved_to = nil
    fallback.watch(ctx)
    assert.is_nil(request.moved_to)
    assert.is_false(fallback.advance(ctx, 500))
    assert.same({ "second", "third" }, changes)
    assert.same({ "orders 503", "second 429" }, recorded)
    assert.same({ { service = "orders", status = 503 }, { service = "second", status = 429 } }, ctx.failures)
  end)

  it("does nothing for the other requests", function()
    local request = helpers.context()
    local ctx = request.ctx.soaig
    fallback.watch(ctx)
    fallback.forget(ctx)
    assert.is_nil(request.moved_to)
    assert.is_false(fallback.advance(ctx, 503))
  end)

  it("leaves out unknown services, gRPC, and more than nginx can follow", function()
    local ctx, request = call({ "none", "calls", "second", "third", "second", "third", "second" })
    assert.equal(4, #ctx.replacements)
    assert.equal(3, #request.logs)
    assert.matches("service none cannot replace orders", request.logs[1].message)
  end)

  it("sends nothing to a service that is turned off", function()
    local ctx, request = call({ "off", "second" })
    fallback.advance(ctx, 503)
    assert.equal("second", ctx.service.name)
    assert.is_false(fallback.advance(ctx, 503))
    assert.equal(1, #request.logs)
  end)

  it("removes what was meant for the previous service", function()
    local accept = { "a", "b" }
    local ctx, request = call({ "second" }, { headers = { ["X-A"] = "1", Accept = accept, Gone = "1" }, args = { q = "1" } })
    ctx.original.args = "q=1"
    ngx.req.set_header("Authorization", "Bearer secret")
    ngx.req.set_header("X-A", "2")
    ngx.req.clear_header("Gone")
    ngx.req.set_uri_args({ q = "1", api_key = "secret" })
    fallback.advance(ctx, 503)
    assert.same({ ["X-A"] = "1", Accept = accept, gone = "1" }, request.request_headers)
    assert.equal("q=1", ngx.req.get_uri_args())
  end)

  it("keeps the context of a request until its end", function()
    local ctx, request = call({ "second" })
    fallback.watch(ctx)
    request.ctx.soaig = nil
    assert.equal(ctx, fallback.resume())
    assert.equal(ctx, request.ctx.soaig)
    assert.equal(ctx, fallback.resume())
    fallback.forget(ctx)
    assert.is_nil(fallback.resume())
  end)
end)
