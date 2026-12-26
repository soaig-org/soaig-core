local base64 = require "ngx.base64"
local cjson = require "cjson.safe"
local http = require "soaig.http"
local pkey = require "resty.openssl.pkey"
local plugin = require "plugins.oidc.handler"
local resty_sha256 = require "resty.sha256"
local secrets = require "soaig.secrets"
local soaig = require "soaig"

local rsa = pkey.new({ type = "RSA", bits = 2048 })

local function s256(text)
  local sha = resty_sha256:new()
  sha:update(text)
  return base64.encode_base64url(sha:final())
end

describe("oidc", function()
  local tests = 0
  local now, issuer, settings, secret, provider, calls

  --- What the provider answers, by path. A table is sent as JSON, a text is a failure.
  before_each(function()
    -- The gateway remembers the settings of each provider.
    tests = tests + 1
    issuer = "https://id.test/" .. tests
    now = 1000000
    secret = "password"
    calls = {}
    settings = {
      issuer = issuer, jwks_uri = issuer .. "/keys", authorization_endpoint = issuer .. "/authorize",
      token_endpoint = issuer .. "/token", userinfo_endpoint = issuer .. "/userinfo",
      introspection_endpoint = issuer .. "/introspect", end_session_endpoint = issuer .. "/logout",
    }
    provider = {
      ["/.well-known/openid-configuration"] = settings,
      ["/keys"] = { keys = { helpers.jwk(rsa, { kid = "r1" }) } },
    }
    local function answer_to(url, options)
      local path = url:sub(#issuer + 1)
      calls[path] = (calls[path] or 0) + 1
      calls.last = options
      local answer = provider[path]
      if type(answer) == "function" then
        answer = answer(options)
      end
      if type(answer) ~= "table" then
        return nil, answer or "connection refused"
      end
      return { status = answer.http_status or 200, body = cjson.encode(answer) }
    end
    -- The gateway reads the documents, the plugin does the rest.
    stub(http, "request", answer_to)
    stub(soaig.http, "request", answer_to)
    stub(secrets, "get", function(workspace, name)
      assert.same({ "default", "sso" }, { workspace, name })
      return secret
    end)
  end)

  after_each(function()
    http.request:revert()
    soaig.http.request:revert()
    secrets.get:revert()
    helpers.reset()
  end)

  local function prepare(options)
    local config = {
      issuer = issuer, scopes = { "profile", "email" }, algorithms = { "RS256" }, leeway = 10, session_ttl = 3600,
      required_claims = {}, claim_headers = {}, consumer_claim = "sub", consumer_required = false,
      introspection = false, hide_credentials = false,
    }
    for name, value in pairs(options or {}) do
      config[name] = value
    end
    return plugin.prepare(config)
  end

  local function token(claims, key)
    local all = { iss = issuer, sub = "ann", exp = now + 60, aud = "api" }
    for name, value in pairs(claims or {}) do
      all[name] = value
    end
    return helpers.sign(key or rsa, { alg = "RS256", kid = "r1" }, all)
  end

  local function call(conf, options)
    options = options or {}
    options.now = function() return now end
    options.consumers = { { id = "c1", name = "app", custom_id = "ann", workspace = "default" } }
    local request = helpers.context(options)
    ngx.time = function() return now end
    plugin.access(conf)
    return request
  end

  local function with_token(conf, value, headers)
    headers = headers or {}
    headers.Authorization = "Bearer " .. value
    return call(conf, { headers = headers })
  end

  describe("with the token of an application", function()
    it("only needs the address of the provider", function()
      local conf = prepare({ audiences = { "api" } })
      local value = token()
      local request = with_token(conf, value)
      assert.is_nil(request.exited)
      assert.equal("c1", request.ctx.soaig.consumer.id)
      assert.equal(value, soaig.credentials.proof())
      assert.is_not_nil(request.request_headers.Authorization)
      assert.is_nil(with_token(conf, value).exited)
      assert.equal(1, calls["/.well-known/openid-configuration"])
      assert.equal(1, calls["/keys"])
      assert.same({}, { conf.secret })
    end)

    it("refuses the others", function()
      local conf = prepare({ audiences = { "api" } })
      local request = call(conf, { headers = { Accept = "text/html" } })
      assert.equal(401, request.exited)
      assert.equal('Bearer realm="soaig"', request.header["WWW-Authenticate"])
      request = with_token(conf, token({ aud = "web" }))
      assert.equal(401, request.exited)
      assert.matches('error="invalid_token"', request.header["WWW-Authenticate"])
      assert.equal(401, with_token(conf, "opaque").exited)
      assert.equal(401, with_token(conf, token(nil, pkey.new({ type = "RSA", bits = 2048 }))).exited)
    end)

    it("hides the token and accepts strangers when it is told to", function()
      local request = with_token(prepare({ audiences = { "api" }, hide_credentials = true }), token({ sub = "bob" }))
      assert.is_nil(request.exited)
      assert.is_nil(request.ctx.soaig.consumer)
      assert.is_true(soaig.credentials.accepted())
      assert.is_nil(request.request_headers.Authorization)
      request = with_token(prepare({ audiences = { "api" }, consumer_required = true }), token({ sub = "bob" }))
      assert.equal(403, request.exited)
      assert.matches("known consumer", request.body())
    end)

    it("asks for claims, inside of others too", function()
      local conf = prepare({ audiences = { "api" }, required_claims = {
        ["realm_access.roles"] = { "admin", "editor" }, email_verified = { "true" },
      } })
      local good = { realm_access = { roles = { "reader", "editor" } }, email_verified = true }
      assert.is_nil(with_token(conf, token(good)).exited)
      for _, claims in ipairs({
        {}, { email_verified = true }, { email_verified = true, realm_access = "editor" },
        { email_verified = false, realm_access = good.realm_access },
        { email_verified = true, realm_access = { roles = { "reader" } } },
      }) do
        assert.equal(403, with_token(conf, token(claims)).exited)
      end
    end)

    it("shows the claims to the service, and never what the client wrote", function()
      local conf = prepare({ audiences = { "api" }, claim_headers = {
        ["X-Email"] = "email", ["X-Groups"] = "groups", ["X-Age"] = "age", ["X-Object"] = "object", ["X-None"] = "none",
      } })
      local forged = { ["x-email"] = "root@test", ["X-None"] = "forged", ["X-Object"] = "forged" }
      local headers = with_token(conf, token({
        email = "ann@test\r\nX-Role: root", groups = { "a", "b,c" }, age = 42, object = { a = "b" },
      }), forged).request_headers
      assert.equal("ann@test  X-Role: root", headers["x-email"])
      assert.equal("a,b%2Cc", headers["X-Groups"])
      assert.equal("42", headers["X-Age"])
      assert.is_nil(headers["X-Object"])
      assert.is_nil(headers["X-None"])
    end)

    it("answers 503 when the provider cannot be read", function()
      local conf = prepare({ audiences = { "api" } })
      for _, answer in ipairs({ "connection refused", { issuer = 1 }, { issuer = issuer, jwks_uri = "http://id.test/keys" } }) do
        provider["/.well-known/openid-configuration"] = answer
        assert.equal(503, with_token(conf, token()).exited)
        now = now + 5
      end
      provider["/.well-known/openid-configuration"] = settings
      provider["/keys"] = nil
      assert.equal(503, with_token(conf, token()).exited)
    end)

    it("says when the provider has another name", function()
      settings.issuer = issuer .. "/"
      local request = with_token(prepare({ audiences = { "api" } }), token())
      assert.equal(503, request.exited)
      assert.matches("write it in issuer", request.logs[1].message)
    end)
  end)

  describe("with an opaque token", function()
    local conf, active

    before_each(function()
      active = { active = true, sub = "ann", aud = { "api" } }
      provider["/introspect"] = function(options)
        return ngx.decode_args(options.body).token == "good" and active or { active = false }
      end
      conf = prepare({ audiences = { "api" }, introspection = true, client_id = "gate way", secret = "sso" })
    end)

    it("asks the provider, and remembers for a minute", function()
      assert.same({ "sso" }, plugin.secrets(conf))
      for _ = 1, 2 do
        assert.equal("c1", with_token(conf, "good").ctx.soaig.consumer.id)
      end
      assert.equal(1, calls["/introspect"])
      assert.equal("Basic " .. ngx.encode_base64("gate%20way:password"), calls.last.headers.Authorization)
      assert.equal(401, with_token(conf, "bad").exited)
      now = now + 60
      active = { active = false }
      assert.equal(401, with_token(conf, "good").exited)
      -- The gateway reads the others by itself.
      assert.is_nil(with_token(conf, token()).exited)
      assert.equal(3, calls["/introspect"])
    end)

    it("checks what the provider says", function()
      active.aud = "web"
      local request = with_token(conf, "good")
      assert.equal(401, request.exited)
      assert.matches("audience", request.body())
    end)

    it("sends its password the way that the provider wants", function()
      settings.token_endpoint_auth_methods_supported = { "client_secret_post" }
      with_token(conf, "good")
      assert.is_nil(calls.last.headers.Authorization)
      assert.matches("client_secret=password", calls.last.body)
    end)

    it("answers 503 when the provider does not say", function()
      for _, answer in ipairs({ "timeout", { http_status = 401, error = "invalid_client" }, { http_status = 500 } }) do
        provider["/introspect"] = answer
        assert.equal(503, with_token(conf, "good").exited)
        now = now + 5
      end
      settings.introspection_endpoint = nil
      now = now + 9999
      assert.equal(503, with_token(conf, "good").exited)
    end)

    it("answers 503 without its secret", function()
      secret = nil
      local request = with_token(conf, "good")
      assert.equal(503, request.exited)
      assert.matches("no secret named sso", request.logs[1].message)
    end)
  end)

  describe("with a browser", function()
    local PAGE = { ["Sec-Fetch-Mode"] = "navigate" }
    local browser, identity, sign_in

    --- Options of the sign-in, with others.
    local function application(options)
      local all = {
        client_id = "web", secret = "sso", redirect_uri = "https://app.test/oidc/callback", logout_path = "/oidc/logout",
      }
      for name, value in pairs(options or {}) do
        all[name] = value
      end
      return prepare(all)
    end

    --- Keeps the cookies as a browser does.
    local function receive(request)
      local name, value, options = (request.header["Set-Cookie"] or ""):match("^([^=]+)=([^;]*);(.*)$")
      if name then
        browser[name] = not options:find("Max-Age=0", 1, true) and value or nil
      end
    end

    local function visit(conf, path, args, headers)
      local cookies = {}
      for name, value in pairs(browser) do
        cookies[#cookies + 1] = name .. "=" .. value
      end
      local sent = { Cookie = #cookies > 0 and table.concat(cookies, "; ") or nil }
      for name, value in pairs(headers or PAGE) do
        sent[name] = value
      end
      local query = args and ngx.encode_args(args)
      local request = call(conf, { path = path, args = args, var = { args = query }, headers = sent })
      receive(request)
      return request
    end

    --- Follows the way to the provider. Returns what it was asked.
    local function leave(conf, path, args)
      local request = visit(conf, path or "/orders", args)
      assert.equal(302, request.exited)
      local address, query = request.header.Location:match("^([^?]*)%?(.*)$")
      assert.equal(issuer .. "/authorize", address)
      return ngx.decode_args(query), request
    end

    --- Comes back from the provider.
    local function come_back(conf, args)
      return visit(conf, "/oidc/callback", args)
    end

    before_each(function()
      browser, identity = {}, { aud = "web", email = "ann@test" }
      provider["/token"] = function(options)
        sign_in = ngx.decode_args(options.body)
        return { access_token = "at", id_token = token(identity) }
      end
    end)

    local function sign_in_to(conf, path, args)
      local asked = leave(conf, path, args)
      identity.nonce = asked.nonce
      return come_back(conf, { code = "c0de", state = asked.state, iss = issuer }), asked
    end

    it("signs a person in, then lets them work", function()
      local conf = application({ claim_headers = { ["X-Email"] = "email" } })
      local request, asked = sign_in_to(conf, "/orders", { page = "2" })
      assert.equal("https://app.test/orders?page=2", request.header.Location)
      assert.equal("no-store", request.header["Cache-Control"])
      assert.matches("^__Host%-soaig%-oidc%-%x+=[%w_-]+; Path=/; Max%-Age=3600; HttpOnly; SameSite=Lax; Secure$",
        request.header["Set-Cookie"])
      assert.same({ "code", "web", "https://app.test/oidc/callback", "openid profile email", "S256" },
        { asked.response_type, asked.client_id, asked.redirect_uri, asked.scope, asked.code_challenge_method })
      assert.equal(asked.code_challenge, s256(sign_in.code_verifier))
      assert.same({ "authorization_code", "c0de", "https://app.test/oidc/callback" },
        { sign_in.grant_type, sign_in.code, sign_in.redirect_uri })

      calls = {}
      browser.theme = "dark"
      request = visit(conf, "/orders", nil, { ["X-Email"] = "root@test" })
      assert.is_nil(request.exited)
      assert.equal("c1", request.ctx.soaig.consumer.id)
      assert.equal("ann@test", request.request_headers["X-Email"])
      assert.equal("theme=dark", request.request_headers.Cookie)
      assert.is_not_nil(soaig.credentials.proof())
      -- Nobody asked the provider.
      assert.same({}, calls)
      browser.theme = nil
      assert.is_nil(visit(conf, "/orders").request_headers.Cookie)
    end)

    it("ends the session in time, or with its password", function()
      local conf = application()
      sign_in_to(conf)
      now = now + 3599
      assert.is_nil(visit(conf, "/orders").exited)
      secret = "other"
      assert.equal(302, visit(conf, "/orders").exited)
      secret = "password"
      now = now + 1
      assert.equal(302, visit(conf, "/orders").exited)
    end)

    it("ends the session when the configuration takes other claims", function()
      sign_in_to(application())
      assert.is_nil(visit(application(), "/orders").exited)
      assert.equal(302, visit(application({ required_claims = { groups = { "a" } } }), "/orders").exited)
      assert.equal(302, visit(application({ claim_headers = { ["X-Name"] = "name" } }), "/orders").exited)
    end)

    it("only leads pages to the provider", function()
      local conf = application()
      assert.equal(302, visit(conf, "/", nil, { Accept = "text/html,*/*" }).exited)
      for _, headers in ipairs({
        {}, { Accept = "application/json" }, { Accept = "text/html", ["Sec-Fetch-Mode"] = "cors" },
        -- Without audiences, no token opens the application.
        { Authorization = "Bearer " .. token() },
      }) do
        assert.equal(401, visit(conf, "/", nil, headers).exited)
      end
      assert.equal(401, call(conf, { method = "POST", headers = { Accept = "text/html" } }).exited)
    end)

    it("accepts tokens and people together", function()
      local conf = application({ audiences = { "api" } })
      assert.is_nil(with_token(conf, token()).exited)
      assert.equal(401, with_token(conf, token({ aud = "web" }), { Accept = "text/html" }).exited)
      assert.equal(302, visit(conf, "/").exited)
    end)

    it("works in several tabs, but only in the browser that started", function()
      local conf = application()
      local first = leave(conf, "/first")
      local second = leave(conf, "/second")
      identity.nonce = first.nonce
      assert.equal("https://app.test/first", come_back(conf, { code = "c", state = first.state }).header.Location)
      identity.nonce = second.nonce
      assert.equal("https://app.test/second", come_back(conf, { code = "c", state = second.state }).header.Location)
      browser = {}
      assert.equal(400, come_back(conf, { code = "c", state = first.state }).exited)
      leave(conf)
      assert.equal(400, come_back(conf, { code = "c", state = first.state }).exited)
    end)

    it("refuses a return that it does not expect", function()
      local conf = application()
      local state = leave(conf).state
      local changed = (state:sub(1, 1) == "A" and "B" or "A") .. state:sub(2)
      for _, args in ipairs({
        { code = "c" }, { code = "c", state = "a" }, { code = "c", state = changed },
        { code = "c", state = state, iss = "https://evil.test" },
      }) do
        assert.equal(400, come_back(conf, args).exited)
      end
      assert.equal(403, come_back(conf, { error = "access_denied", state = state }).exited)
      assert.equal(403, come_back(conf, { state = state }).exited)
      now = now + 3600
      assert.equal(400, come_back(conf, { code = "c", state = state }).exited)
    end)

    it("never takes the state of a sign-in for a session", function()
      local conf = application()
      local state = leave(conf).state
      browser[conf.login.cookie] = state
      assert.equal(302, visit(conf, "/orders").exited)
    end)

    it("refuses the wrong identity token", function()
      for message, wrong in pairs({
        ["another sign%-in"] = { nonce = "other" }, ["another application"] = { azp = "mobile" }, ["audience"] = { aud = "api" },
      }) do
        local conf = application()
        local asked = leave(conf)
        identity = { aud = "web", nonce = asked.nonce }
        for name, value in pairs(wrong) do
          identity[name] = value
        end
        local request = come_back(conf, { code = "c", state = asked.state })
        assert.equal(502, request.exited)
        assert.matches(message, request.logs[#request.logs].message)
      end
      local conf = application()
      for _, answer in ipairs({ "timeout", {}, { http_status = 400, error = "invalid_grant" } }) do
        provider["/token"] = answer
        assert.equal(502, sign_in_to(conf).exited)
      end
    end)

    it("completes the claims with the ones of userinfo", function()
      local conf = application({ required_claims = { groups = { "finance" } } })
      provider["/userinfo"] = { sub = "ann", groups = { "finance" }, email = "other@test" }
      assert.equal(302, sign_in_to(conf).exited)
      assert.equal("Bearer at", calls.last.headers.Authorization)
      for _, answer in ipairs({ { sub = "bob", groups = { "finance" } }, "timeout" }) do
        provider["/userinfo"] = answer
        browser = {}
        local request = sign_in_to(conf)
        assert.equal(403, request.exited)
        assert.is_nil(browser[conf.login.cookie])
      end
      settings.userinfo_endpoint = nil
      now = now + 9999
      browser = {}
      assert.equal(403, sign_in_to(conf).exited)
    end)

    it("refuses a session that the browser would drop", function()
      identity.email = ("a"):rep(4000)
      assert.equal(500, sign_in_to(application({ claim_headers = { ["X-Email"] = "email" } })).exited)
    end)

    it("forgets the parameters of a very long address", function()
      local request = sign_in_to(application(), "/orders", { q = ("a"):rep(3000) })
      assert.equal("https://app.test/orders", request.header.Location)
    end)

    it("signs people out", function()
      local conf = application()
      sign_in_to(conf)
      assert.is_not_nil(browser[conf.login.cookie])
      local request = visit(conf, "/oidc/logout")
      assert.equal(issuer .. "/logout?client_id=web", request.header.Location)
      assert.is_nil(browser[conf.login.cookie])
      assert.equal(302, visit(conf, "/orders").exited)

      settings.end_session_endpoint = nil
      now = now + 9999
      assert.equal(200, visit(conf, "/oidc/logout").exited)
    end)

    it("works without TLS, for a test on a machine", function()
      local conf = application({ redirect_uri = "http://localhost:8000/oidc/callback" })
      local request = sign_in_to(conf)
      assert.equal("http://localhost:8000/orders", request.header.Location)
      assert.matches("^soaig%-oidc%-", request.header["Set-Cookie"])
      assert.is_nil(request.header["Set-Cookie"]:find("Secure", 1, true))
    end)

    it("reads the cookies of several headers", function()
      local conf = application()
      sign_in_to(conf)
      local cookie = conf.login.cookie .. "=" .. browser[conf.login.cookie]
      local request = call(conf, { headers = { cookie = { "a=1", cookie, "flag" } } })
      assert.is_nil(request.exited)
      assert.equal("a=1; flag", request.request_headers.cookie)
    end)

    it("answers 503 when the provider cannot help", function()
      local conf = application()
      settings.authorization_endpoint = "http://id.test/authorize"
      assert.equal(503, visit(conf, "/orders").exited)
      conf = application({ issuer = "https://down.test" })
      assert.equal(503, visit(conf, "/orders").exited)
      assert.equal(503, come_back(conf, {}).exited)
    end)
  end)
end)
