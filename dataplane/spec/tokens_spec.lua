local cjson = require "cjson.safe"
local encode = require("ngx.base64").encode_base64url
local http = require "soaig.http"
local pkey = require "resty.openssl.pkey"
local tokens = require "soaig.tokens"

local rsa = pkey.new({ type = "RSA", bits = 2048 })
local ec = pkey.new({ type = "EC", curve = "prime256v1" })
local ed = pkey.new({ type = "Ed25519" })
local jwk = helpers.jwk

describe("tokens", function()
  local now, answer, requests, uri
  local tests = 0

  before_each(function()
    -- The gateway remembers the keys of each address.
    tests = tests + 1
    uri = "https://id.test/keys/" .. tests
    now = 1000000
    requests = 0
    answer = {
      status = 200,
      body = cjson.encode({ keys = {
        jwk(rsa, { kid = "r1", alg = "RS256", use = "sig" }), jwk(ec, { kid = "e1" }), jwk(ed, { kid = "d1" }),
        { kty = "oct", k = "c2VjcmV0", kid = "o1" }, { kty = "RSA", kid = "broken" }, jwk(rsa, { kid = "enc", use = "enc" }),
      } }),
    }
    stub(http, "request", function()
      requests = requests + 1
      if type(answer) == "string" then
        return nil, answer
      end
      return answer
    end)
  end)

  after_each(function()
    http.request:revert()
    helpers.reset()
  end)

  local function verifier(options)
    options = options or {}
    options.issuer, options.leeway = "https://id.test", 10
    options.algorithms = { "RS256", "ES256", "EdDSA", "PS256" }
    return tokens.verifier(options)
  end

  --- False leaves the identifier of the key out.
  local function kid_of(options)
    if options.kid ~= false then
      return options.kid or "r1"
    end
  end

  local function token(options)
    options = options or {}
    local claims = { iss = "https://id.test", sub = "user-1", exp = now + 60, aud = "api" }
    for name, value in pairs(options.claims or {}) do
      claims[name] = value
    end
    return helpers.sign(options.key or rsa, { alg = options.alg or "RS256", kid = kid_of(options), crit = options.crit }, claims)
  end

  --- Returns nil for a token that is accepted or the status of the refusal, the request and
  -- the message.
  local function verify(value, options)
    options = options or {}
    local request = helpers.request({ no_timer = options.no_timer, now = function() return now end })
    ngx.time = function() return now end
    local claims, message, status = tokens.verify(options.verifier or verifier(), value, uri)
    return not claims and (status or 401) or nil, request, message
  end

  it("accepts every kind of signature", function()
    for _, options in ipairs({
      {}, { alg = "ES256", kid = "e1", key = ec }, { alg = "EdDSA", kid = "d1", key = ed },
    }) do
      assert.is_nil((verify(token(options))), options.alg)
    end
    assert.equal(1, requests)
    -- This key is reserved to RS256.
    assert.equal(401, (verify(token({ alg = "PS256" }))))
  end)

  it("accepts a key in PEM format", function()
    local options = { verifier = verifier({ public_key = rsa:to_PEM("public") }) }
    assert.is_nil((verify(token(), options)))
    assert.is_nil((verify(token({ alg = "PS256" }), options)))
    assert.equal(401, (verify(token({ alg = "ES256", key = ec }), options)))
    assert.equal(0, requests)
    local prepared, err = verifier({ public_key = "-----BEGIN PUBLIC KEY-----" })
    assert.is_nil(prepared)
    assert.matches("invalid public_key", err)
  end)

  it("refuses malformed tokens", function()
    for _, value in ipairs({ "a", "a.b", "a.b.c", "a.b.c.d", encode("1") .. "." .. encode("{}") .. ".abcd" }) do
      local status, _, message = verify(value)
      assert.equal(401, status)
      assert.matches("malformed", message)
    end
  end)

  it("refuses forged signatures", function()
    assert.equal(401, (verify(token({ key = pkey.new({ type = "RSA", bits = 2048 }) }))))
    local header, _, signature = token():match("^(.*)%.(.*)%.(.*)$")
    local claims = encode(cjson.encode({ iss = "https://id.test", sub = "user-1", exp = now + 9999 }))
    assert.equal(401, (verify(header .. "." .. claims .. "." .. signature)))
    for _, alg in ipairs({ "none", "HS256", "RS512" }) do
      local status, _, message = verify(token({ alg = alg }))
      assert.equal(401, status)
      assert.matches("algorithm", message)
    end
    assert.equal(401, (verify(token({ crit = { "exp" } }))))
    -- A signature of the wrong size never reaches the library.
    assert.equal(401, (verify(token({ alg = "ES256", kid = "e1", key = ec }) .. "AAAA")))
  end)

  it("checks the claims", function()
    local options = { verifier = verifier({ audiences = { "api", "other" } }) }
    for expected, claims in pairs({
      ["expired"] = { exp = now - 10 },
      ["not valid yet"] = { nbf = now + 11 },
      ["issuer"] = { iss = "https://evil.test" },
      ["audience"] = { aud = { "web" } },
    }) do
      local status, _, message = verify(token({ claims = claims }), options)
      assert.equal(401, status)
      assert.matches(expected, message)
    end
    assert.equal(401, (verify(token({ claims = { exp = "never" } }), options)))
    assert.equal(401, (verify(token({ claims = { nbf = "now" } }), options)))
    assert.is_nil((verify(token({ claims = { exp = now - 9, nbf = now + 10, aud = { "web", "api" } } }), options)))
  end)

  it("reads the keys again for a new one, but not too often", function()
    local rotated = pkey.new({ type = "RSA", bits = 2048 })
    local value = token({ kid = "r2", key = rotated })
    assert.equal(401, (verify(value)))
    answer = { status = 200, body = cjson.encode({ keys = { jwk(rotated, { kid = "r2" }) } }) }
    assert.equal(401, (verify(value)))
    assert.equal(1, requests)
    now = now + 30
    assert.is_nil((verify(value)))
    assert.equal(2, requests)
  end)

  it("keeps the known keys while the issuer is down", function()
    local value = token()
    assert.is_nil((verify(value)))
    now = now + 600
    answer = "connection refused"
    value = token()
    local status, request = verify(value)
    assert.is_nil(status)
    -- No request waits for the issuer.
    assert.equal(1, requests)
    request.timer.callback(true)
    assert.equal(1, requests)
    request.timer.callback(false)
    assert.equal(2, requests)
    status, request = verify(value)
    assert.is_nil(status)
    assert.is_nil(request.timer.callback)
    now = now + 5
    status, request = verify(value)
    assert.is_nil(status)
    assert.is_not_nil(request.timer.callback)
  end)

  it("waits for the keys after a long time without a request", function()
    local value = token({ claims = { exp = now + 9999 } })
    assert.is_nil((verify(value)))
    now = now + 1200
    answer = { status = 200, body = cjson.encode({ keys = { jwk(ec, { kid = "e1" }) } }) }
    assert.equal(401, (verify(value)))
    assert.equal(2, requests)
  end)

  it("goes on with the known keys when no timer is available", function()
    assert.is_nil((verify(token())))
    now = now + 600
    local status, request = verify(token(), { no_timer = true })
    assert.is_nil(status)
    assert.matches("cannot read", request.logs[1].message)
  end)

  it("tries every key when the token names none", function()
    local second = pkey.new({ type = "RSA", bits = 2048 })
    answer = { status = 200, body = cjson.encode({ keys = { jwk(rsa, { kid = "r1" }), jwk(second, { kid = "r2" }) } }) }
    assert.is_nil((verify(token({ kid = false, key = second }))))
    assert.is_nil((verify(token({ kid = false }))))
    assert.equal(401, (verify(token({ kid = false, key = pkey.new({ type = "RSA", bits = 2048 }) }))))
    assert.equal(401, (verify(token({ kid = "r1", key = second }))))
  end)

  it("checks a signature once, and the claims each time", function()
    local value = token()
    assert.is_nil((verify(value)))
    local mt = getmetatable(rsa).__index
    local signature = stub(mt, "verify", function() error("the signature is checked again") end)
    local again = verify(value)
    now = now + 70
    local late, _, message = verify(value)
    signature:revert()
    assert.is_nil(again)
    assert.equal(401, late)
    assert.matches("expired", message)
  end)

  it("forgets the signatures of a key that its issuer took away", function()
    local value = token({ claims = { exp = now + 9999 } })
    assert.is_nil((verify(value)))
    now = now + 600
    answer = { status = 200, body = cjson.encode({ keys = { jwk(ec, { kid = "e1" }) } }) }
    local _, request = verify(value)
    request.timer.callback(false)
    assert.equal(401, (verify(value)))
  end)

  it("answers 503 when no key was ever read", function()
    for _, value in ipairs({ "connection refused", { status = 500 }, { status = 200, body = "no" } }) do
      answer = value
      assert.equal(503, (verify(token())))
      now = now + 5
    end
  end)

  it("sends one request to the issuer for many clients", function()
    local value = token()
    http.request:revert()
    stub(http, "request", function()
      requests = requests + 1
      coroutine.yield()
      return answer
    end)
    local other = ngx.thread.spawn(function() return (verify(value)) end)
    local status = verify(value)
    assert.is_nil(status)
    assert.is_true((ngx.thread.wait(other)))
    assert.equal(1, requests)
  end)

  it("survives a crash of the client", function()
    http.request:revert()
    stub(http, "request", function() error("boom") end)
    assert.has_error(function() verify(token()) end)
    assert.has_error(function() verify(token()) end)
  end)
end)
