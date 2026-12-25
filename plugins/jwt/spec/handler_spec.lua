local cjson = require "cjson.safe"
local encode = require("ngx.base64").encode_base64url
local pkey = require "resty.openssl.pkey"
local soaig = require "soaig"

local rsa = pkey.new({ type = "RSA", bits = 2048 })
local ec = pkey.new({ type = "EC", curve = "prime256v1" })
local ed = pkey.new({ type = "Ed25519" })

local function jwk(key, extra)
  local document = cjson.decode(key:tostring("public", "JWK"))
  for name, value in pairs(extra) do
    document[name] = value
  end
  return document
end

describe("jwt", function()
  local plugin, now, answer, requests

  before_each(function()
    plugin = helpers.fresh("plugins.jwt.handler")
    now = 1000000
    requests = 0
    answer = {
      status = 200,
      body = cjson.encode({ keys = {
        jwk(rsa, { kid = "r1", alg = "RS256", use = "sig" }), jwk(ec, { kid = "e1" }), jwk(ed, { kid = "d1" }),
        { kty = "oct", k = "c2VjcmV0", kid = "o1" }, { kty = "RSA", kid = "broken" }, jwk(rsa, { kid = "enc", use = "enc" }),
      } }),
    }
    stub(soaig.http, "request", function()
      requests = requests + 1
      if type(answer) == "string" then
        return nil, answer
      end
      return answer
    end)
  end)

  after_each(function()
    soaig.http.request:revert()
    helpers.reset()
  end)

  local function prepare(options)
    local config = {
      issuer = "https://id.test", jwks_uri = "https://id.test/keys", algorithms = { "RS256", "ES256", "EdDSA", "PS256" },
      consumer_claim = "sub", consumer_required = true, leeway = 10, hide_credentials = false,
    }
    for name, value in pairs(options or {}) do
      config[name] = value or nil
    end
    return plugin.prepare(config)
  end

  --- False leaves the identifier of the key out.
  local function kid_of(options)
    if options.kid ~= false then
      return options.kid or "r1"
    end
  end

  local function token(options)
    options = options or {}
    local header = { alg = options.alg or "RS256", kid = kid_of(options), crit = options.crit }
    local claims = { iss = "https://id.test", sub = "user-1", exp = now + 60, aud = "api" }
    for name, value in pairs(options.claims or {}) do
      claims[name] = value
    end
    local signed = encode(cjson.encode(header)) .. "." .. encode(cjson.encode(claims))
    local key = options.key or rsa
    local signature
    if header.alg:sub(1, 2) == "ES" then
      signature = key:sign(signed, "sha256", nil, { ecdsa_use_raw = true })
    elseif header.alg == "PS256" then
      signature = key:sign(signed, "sha256", pkey.PADDINGS.RSA_PKCS1_PSS_PADDING)
    elseif header.alg == "EdDSA" then
      signature = key:sign(signed)
    else
      signature = key:sign(signed, "sha256")
    end
    return signed .. "." .. encode(signature)
  end

  local function call(conf, value, options)
    local request = helpers.context({
      no_timer = options and options.no_timer,
      headers = { Authorization = value and "Bearer " .. value },
      consumers = { { id = "c1", name = "app", custom_id = "user-1", workspace = "default" } },
      now = function() return now end,
    })
    ngx.time = function() return now end
    plugin.access(conf)
    return request.exited, request
  end

  it("accepts every kind of signature", function()
    local conf = prepare()
    for _, options in ipairs({
      {}, { alg = "ES256", kid = "e1", key = ec }, { alg = "EdDSA", kid = "d1", key = ed },
    }) do
      local status, request = call(conf, token(options))
      assert.is_nil(status, options.alg)
      assert.equal("c1", request.ctx.soaig.consumer.id)
      assert.is_not_nil(request.request_headers.Authorization)
    end
    assert.equal(1, requests)
    -- This key is reserved to RS256.
    assert.equal(401, (call(conf, token({ alg = "PS256" }))))
  end)

  it("accepts a key in PEM format", function()
    local conf = prepare({ jwks_uri = false, public_key = rsa:to_PEM("public") })
    assert.is_nil((call(conf, token())))
    assert.is_nil((call(conf, token({ alg = "PS256" }))))
    assert.equal(401, (call(conf, token({ alg = "ES256", key = ec }))))
    assert.equal(0, requests)
    local prepared, err = prepare({ jwks_uri = false, public_key = "-----BEGIN PUBLIC KEY-----" })
    assert.is_nil(prepared)
    assert.matches("invalid public_key", err)
  end)

  it("refuses missing and malformed tokens", function()
    local conf = prepare()
    local status, request = call(conf)
    assert.equal(401, status)
    assert.equal('Bearer realm="soaig"', request.header["WWW-Authenticate"])
    for _, value in ipairs({ "a", "a.b", "a.b.c", "a.b.c.d", encode("1") .. "." .. encode("{}") .. ".abcd" }) do
      status, request = call(conf, value)
      assert.equal(401, status)
      assert.matches("malformed", request.body())
    end
  end)

  it("refuses forged signatures", function()
    local conf = prepare()
    local other = pkey.new({ type = "RSA", bits = 2048 })
    assert.equal(401, (call(conf, token({ key = other }))))
    local header, _, signature = token():match("^(.*)%.(.*)%.(.*)$")
    local claims = encode(cjson.encode({ iss = "https://id.test", sub = "user-1", exp = now + 9999 }))
    assert.equal(401, (call(conf, header .. "." .. claims .. "." .. signature)))
    for _, alg in ipairs({ "none", "HS256", "RS512" }) do
      local status, request = call(conf, token({ alg = alg }))
      assert.equal(401, status)
      assert.matches("algorithm", request.body())
    end
    assert.equal(401, (call(conf, token({ crit = { "exp" } }))))
    -- A signature of the wrong size never reaches the library.
    assert.equal(401, (call(conf, token({ alg = "ES256", kid = "e1", key = ec }) .. "AAAA")))
  end)

  it("checks the claims", function()
    local conf = prepare({ audiences = { "api", "other" } })
    for message, claims in pairs({
      ["expired"] = { exp = now - 10 },
      ["not valid yet"] = { nbf = now + 11 },
      ["issuer"] = { iss = "https://evil.test" },
      ["audience"] = { aud = { "web" } },
    }) do
      local status, request = call(conf, token({ claims = claims }))
      assert.equal(401, status)
      assert.matches(message, request.body())
    end
    assert.equal(401, (call(conf, token({ claims = { exp = "never" } }))))
    assert.equal(401, (call(conf, token({ claims = { nbf = "now" } }))))
    assert.is_nil((call(conf, token({ claims = { exp = now - 9, nbf = now + 10, aud = { "web", "api" } } }))))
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

  it("reads the keys again for a new one, but not too often", function()
    local conf = prepare()
    local rotated = pkey.new({ type = "RSA", bits = 2048 })
    local value = token({ kid = "r2", key = rotated })
    assert.equal(401, (call(conf, value)))
    answer = { status = 200, body = cjson.encode({ keys = { jwk(rotated, { kid = "r2" }) } }) }
    assert.equal(401, (call(conf, value)))
    assert.equal(1, requests)
    now = now + 30
    assert.is_nil((call(conf, value)))
    assert.equal(2, requests)
  end)

  it("keeps the known keys while the issuer is down", function()
    local conf = prepare()
    local value = token()
    assert.is_nil((call(conf, value)))
    now = now + 600
    answer = "connection refused"
    value = token()
    local status, request = call(conf, value)
    assert.is_nil(status)
    -- No request waits for the issuer.
    assert.equal(1, requests)
    request.timer.callback(true)
    assert.equal(1, requests)
    request.timer.callback(false)
    assert.equal(2, requests)
    status, request = call(conf, value)
    assert.is_nil(status)
    assert.is_nil(request.timer.callback)
    now = now + 5
    status, request = call(conf, value)
    assert.is_nil(status)
    assert.is_not_nil(request.timer.callback)
  end)

  it("waits for the keys after a long time without a request", function()
    local conf = prepare()
    local value = token({ claims = { exp = now + 9999 } })
    assert.is_nil((call(conf, value)))
    now = now + 1200
    answer = { status = 200, body = cjson.encode({ keys = { jwk(ec, { kid = "e1" }) } }) }
    assert.equal(401, (call(conf, value)))
    assert.equal(2, requests)
  end)

  it("goes on with the known keys when no timer is available", function()
    local conf = prepare()
    assert.is_nil((call(conf, token())))
    now = now + 600
    local status, request = call(conf, token(), { no_timer = true })
    assert.is_nil(status)
    assert.matches("cannot read", request.logs[1].message)
  end)

  it("tries every key when the token names none", function()
    local second = pkey.new({ type = "RSA", bits = 2048 })
    answer = { status = 200, body = cjson.encode({ keys = { jwk(rsa, { kid = "r1" }), jwk(second, { kid = "r2" }) } }) }
    local conf = prepare()
    assert.is_nil((call(conf, token({ kid = false, key = second }))))
    assert.is_nil((call(conf, token({ kid = false }))))
    assert.equal(401, (call(conf, token({ kid = false, key = pkey.new({ type = "RSA", bits = 2048 }) }))))
    assert.equal(401, (call(conf, token({ kid = "r1", key = second }))))
  end)

  it("checks a signature once, and the claims each time", function()
    local conf = prepare()
    local value = token()
    assert.is_nil((call(conf, value)))
    local mt = getmetatable(rsa).__index
    local verify = stub(mt, "verify", function() error("the signature is checked again") end)
    local again = call(conf, value)
    now = now + 70
    local late, request = call(conf, value)
    verify:revert()
    assert.is_nil(again)
    assert.equal(401, late)
    assert.matches("expired", request.body())
  end)

  it("forgets the signatures of a key that its issuer took away", function()
    local conf = prepare()
    local value = token({ claims = { exp = now + 9999 } })
    assert.is_nil((call(conf, value)))
    now = now + 600
    answer = { status = 200, body = cjson.encode({ keys = { jwk(ec, { kid = "e1" }) } }) }
    local _, request = call(conf, value)
    request.timer.callback(false)
    assert.equal(401, (call(conf, value)))
  end)

  it("answers 503 when no key was ever read", function()
    local conf = prepare()
    for _, value in ipairs({ "connection refused", { status = 500 }, { status = 200, body = "no" } }) do
      answer = value
      assert.equal(503, (call(conf, token())))
      now = now + 5
    end
  end)

  it("sends one request to the issuer for many clients", function()
    local conf = prepare()
    local value = token()
    soaig.http.request:revert()
    stub(soaig.http, "request", function()
      requests = requests + 1
      coroutine.yield()
      return answer
    end)
    local other = ngx.thread.spawn(function() return (call(conf, value)) end)
    local status = call(conf, value)
    assert.is_nil(status)
    assert.is_true((ngx.thread.wait(other)))
    assert.equal(1, requests)
  end)

  it("survives a crash of the client", function()
    local conf = prepare()
    soaig.http.request:revert()
    stub(soaig.http, "request", function() error("boom") end)
    assert.has_error(function() call(conf, token()) end)
    assert.has_error(function() call(conf, token()) end)
  end)
end)
