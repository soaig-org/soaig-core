local cjson = require "cjson.safe"
local http = require "soaig.http"
local pkey = require "resty.openssl.pkey"
local plugin = require "plugins.jwt.handler"
local soaig = require "soaig"

local rsa = pkey.new({ type = "RSA", bits = 2048 })

describe("jwt", function()
  local now, answer, tests = 1000000, nil, 0

  before_each(function()
    -- The gateway remembers the keys of each address.
    tests = tests + 1
    answer = { status = 200, body = cjson.encode({ keys = { helpers.jwk(rsa, { kid = "r1" }) } }) }
    stub(http, "request", function() return answer end)
  end)

  after_each(function()
    http.request:revert()
    helpers.reset()
  end)

  local function prepare(options)
    local config = {
      issuer = "https://id.test", jwks_uri = "https://id.test/keys/" .. tests, algorithms = { "RS256" },
      consumer_claim = "sub", consumer_required = true, leeway = 10, hide_credentials = false,
    }
    for name, value in pairs(options or {}) do
      config[name] = value or nil
    end
    return plugin.prepare(config)
  end

  local function token(options)
    local claims = { iss = "https://id.test", sub = "user-1", exp = now + 60, aud = "api" }
    for name, value in pairs(options and options.claims or {}) do
      claims[name] = value
    end
    return helpers.sign(rsa, { alg = "RS256", kid = "r1" }, claims)
  end

  local function call(conf, value)
    local request = helpers.context({
      headers = { Authorization = value and "Bearer " .. value },
      consumers = { { id = "c1", name = "app", custom_id = "user-1", workspace = "default" } },
      now = function() return now end,
    })
    ngx.time = function() return now end
    plugin.access(conf)
    return request.exited, request
  end

  it("accepts a token", function()
    local status, request = call(prepare(), token())
    assert.is_nil(status)
    assert.equal("c1", request.ctx.soaig.consumer.id)
    assert.is_not_nil(request.request_headers.Authorization)
  end)

  it("accepts a key in PEM format", function()
    answer = nil
    assert.is_nil((call(prepare({ jwks_uri = false, public_key = rsa:to_PEM("public") }), token())))
    local prepared, err = prepare({ jwks_uri = false, public_key = "-----BEGIN PUBLIC KEY-----" })
    assert.is_nil(prepared)
    assert.matches("invalid public_key", err)
  end)

  it("refuses missing and wrong tokens", function()
    local conf = prepare({ audiences = { "web" } })
    local status, request = call(conf)
    assert.equal(401, status)
    assert.equal('Bearer realm="soaig"', request.header["WWW-Authenticate"])
    for value, message in pairs({ a = "malformed", [token()] = "audience" }) do
      status, request = call(conf, value)
      assert.equal(401, status)
      assert.matches(message, request.body())
      assert.matches('error="invalid_token"', request.header["WWW-Authenticate"])
    end
  end)

  it("answers 503 when no key was ever read", function()
    answer = nil
    assert.equal(503, (call(prepare(), token())))
  end)

  it("handles unknown consumers", function()
    local unknown = token({ claims = { sub = "user-2" } })
    assert.equal(403, (call(prepare(), unknown)))
    assert.is_false(soaig.credentials.accepted())
    assert.equal(403, (call(prepare({ consumer_claim = "client_id" }), token())))
    local status, request = call(prepare({ consumer_required = false, hide_credentials = true }), unknown)
    assert.is_nil(status)
    assert.is_nil(request.ctx.soaig.consumer)
    assert.equal(unknown, soaig.credentials.proof())
    assert.is_nil(request.request_headers.Authorization)
  end)

  describe("for the applications that sign people in", function()
    local RESOURCE = "https://mcp.test/orders/mcp"
    local METADATA = "/orders/mcp/.well-known/oauth-protected-resource"

    local function ask(conf, path)
      local request = helpers.context({ path = path })
      plugin.access(conf)
      return request
    end

    it("says who issues the tokens, without a token", function()
      local request = ask(prepare({ resource = RESOURCE, scopes = { "orders", "openid" } }), METADATA)
      assert.equal(200, request.exited)
      assert.equal("application/json", request.header["Content-Type"])
      assert.same({
        resource = RESOURCE,
        authorization_servers = { "https://id.test" },
        scopes_supported = { "orders", "openid" },
        bearer_methods_supported = { "header" },
      }, cjson.decode(request.body()))
    end)

    it("protects every other path", function()
      local conf = prepare({ resource = RESOURCE })
      for _, path in ipairs({ "/orders/mcp", METADATA .. "/x", "/.well-known/oauth-protected-resource" }) do
        assert.equal(401, ask(conf, path).exited, path)
      end
      assert.equal(401, ask(prepare(), METADATA).exited)
    end)

    it("leads there when it refuses a request", function()
      local function challenge(options)
        return ask(prepare(options), "/orders/mcp").header["WWW-Authenticate"]
      end
      local expected = 'Bearer realm="soaig", resource_metadata="https://mcp.test' .. METADATA .. '"'
      assert.equal(expected, challenge({ resource = RESOURCE }))
      assert.equal(expected .. ', scope="orders openid"', challenge({ resource = RESOURCE, scopes = { "orders", "openid" } }))
      assert.equal('Bearer realm="soaig"', challenge())
    end)

    it("accepts an address without a path", function()
      for _, resource in ipairs({ "https://mcp.test", "https://mcp.test/" }) do
        local request = ask(prepare({ resource = resource }), "/.well-known/oauth-protected-resource")
        assert.equal(200, request.exited)
        assert.equal(resource, cjson.decode(request.body()).resource)
      end
    end)

    it("only accepts the tokens issued for this address", function()
      local conf = prepare({ resource = RESOURCE })
      assert.equal(401, (call(conf, token())))
      assert.is_nil((call(conf, token({ claims = { aud = RESOURCE } }))))
      -- Some issuers cannot put an address in the token.
      conf = prepare({ resource = RESOURCE, audiences = { "api" } })
      assert.is_nil((call(conf, token())))
      assert.equal(401, (call(conf, token({ claims = { aud = RESOURCE } }))))
    end)
  end)
end)
