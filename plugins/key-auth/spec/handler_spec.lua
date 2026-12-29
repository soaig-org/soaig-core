local plugin = require "plugins.key-auth.handler"
local soaig = require "soaig"

describe("key-auth", function()
  after_each(helpers.reset)

  local function call(options)
    local conf = { header_names = options.names or { "X-API-Key" }, query_names = options.query_names, hide_credentials = options.hide ~= false }
    local request = helpers.context({
      headers = options.headers, args = options.args,
      consumers = { { id = "c1", name = "app", workspace = options.workspace or "default" } },
      credentials = { ["key-auth"] = { [soaig.crypto.sha256("secret")] = { consumer = "c1", expires_at = options.expires_at } } },
    })
    plugin.access(conf)
    return request
  end

  it("accepts a known key and hides it", function()
    local request = call({ headers = { ["X-API-Key"] = "secret" } })
    assert.is_nil(request.exited)
    assert.equal("app", request.ctx.soaig.consumer.name)
    assert.same({}, request.request_headers)
  end)

  it("can forward the key", function()
    assert.equal("secret", call({ headers = { ["X-API-Key"] = "secret" }, hide = false }).request_headers["X-API-Key"])
  end)

  it("accepts a bearer token", function()
    assert.is_nil(call({ names = { "X-API-Key", "Authorization" }, headers = { Authorization = "Bearer secret" } }).exited)
  end)

  it("reads the query only on demand", function()
    assert.equal(401, call({ args = { apikey = "secret" } }).exited)
    local request = call({ args = { apikey = "secret", a = "1" }, query_names = { "none", "apikey" } })
    assert.is_nil(request.exited)
    assert.same({ a = "1" }, request.req.get_uri_args())
  end)

  it("refuses everything else", function()
    for _, options in ipairs({
      {}, { headers = { ["X-API-Key"] = "" } }, { headers = { ["X-API-Key"] = "wrong" } },
      { headers = { ["X-API-Key"] = ("x"):rep(513) } },
      { headers = { ["X-API-Key"] = "secret" }, expires_at = 1 },
      { headers = { ["X-API-Key"] = "secret" }, workspace = "other" },
    }) do
      local request = call(options)
      assert.equal(401, request.exited)
      assert.equal('Key realm="soaig"', request.header["WWW-Authenticate"])
      assert.is_nil(request.ctx.soaig.consumer)
    end
  end)

  it("accepts a key that expires later", function()
    assert.is_nil(call({ headers = { ["X-API-Key"] = "secret" }, expires_at = ngx.time() + 60 }).exited)
  end)

  it("tells the plugins that write logs where the key is", function()
    call({ names = { "X-Partner" }, headers = { ["X-Partner"] = "wrong" }, hide = false })
    assert.is_true(soaig.request.is_secret("x-partner"))
    call({ args = { k = "secret" }, query_names = { "k" }, hide = false })
    assert.is_true(soaig.request.is_secret("k"))
  end)
end)
