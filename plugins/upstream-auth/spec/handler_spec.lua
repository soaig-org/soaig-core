local cjson = require "cjson.safe"
local soaig = require "soaig"

describe("upstream-auth", function()
  local plugin, time, secrets, real_get

  before_each(function()
    helpers.fresh("plugins.upstream-auth.oauth2")
    plugin = helpers.fresh("plugins.upstream-auth.handler")
    time, secrets, real_get = 1000, { crm = "s3cret" }, soaig.secrets.get
    soaig.secrets.get = function(name) return secrets[name] end
  end)
  after_each(function()
    soaig.secrets.get = real_get
    helpers.reset()
  end)

  local function prepare(options)
    local config = { secret = "crm", header_name = "Authorization", hide_client = true }
    for name, value in pairs(options or {}) do
      config[name] = value
    end
    return plugin.prepare(config)
  end

  local function call(conf, options)
    options = options or {}
    options.now = function() return time end
    local request = helpers.context(options)
    plugin.access(conf)
    return request
  end

  --- Ends a request with this status of the service.
  local function finish(request, status)
    request.status = status
    plugin.header_filter()
    plugin.log()
  end

  describe("with a token", function()
    it("replaces what identifies the client", function()
      local request = call(prepare(), { headers = { Authorization = "Bearer mine", Cookie = "session=1", ["X-A"] = "1" } })
      assert.is_nil(request.exited)
      assert.same({ Authorization = "Bearer s3cret", ["X-A"] = "1" }, request.request_headers)
      assert.equal("1", request.var.soaig_hide_client)
    end)

    it("tells a service of the company who the client is", function()
      assert.is_nil(call(prepare({ hide_client = false })).var.soaig_hide_client)
    end)

    it("writes the header that the service wants", function()
      local function headers(options)
        return call(prepare(options), { headers = { Authorization = "Bearer mine" } }).request_headers
      end
      assert.same({ ["X-API-Key"] = "s3cret" }, headers({ header_name = "X-API-Key" }))
      assert.same({ ["X-API-Key"] = "Key s3cret" }, headers({ header_name = "X-API-Key", scheme = "Key" }))
      assert.same({ Authorization = "Token s3cret" }, headers({ scheme = "Token" }))
      assert.same({ authorization = "s3cret" }, headers({ header_name = "authorization", scheme = "none" }))
    end)

    it("replaces a query parameter", function()
      local request = call(prepare({ query_name = "api_key" }), { args = { api_key = { "a", "b" }, page = "2" } })
      assert.same({ api_key = "s3cret", page = "2" }, request.req.get_uri_args())
      assert.is_true(soaig.request.is_secret("api_key"))
      assert.same({}, request.request_headers)
    end)

    it("tells the plugins that write logs where the secret is", function()
      call(prepare({ header_name = "X-Shop-Token" }))
      assert.is_true(soaig.request.is_secret("x-shop-token"))
      assert.is_false(soaig.request.is_secret("X-Other"))
    end)

    it("follows a secret that changes", function()
      local conf = prepare()
      call(conf)
      secrets.crm = "new"
      assert.equal("Bearer new", call(conf).request_headers.Authorization)
    end)

    it("does not call the service without the secret", function()
      local request = call(prepare({ secret = "none" }), { headers = { Authorization = "Bearer mine" } })
      assert.equal(503, request.exited)
      assert.equal("service_credentials_unavailable", cjson.decode(request.body()).error.code)
      assert.matches("no secret named none", request.logs[1].message)
    end)
  end)

  it("tells which secret it needs", function()
    assert.same({ "crm" }, plugin.secrets(prepare()))
  end)

  it("presents a name and a password", function()
    local request = call(prepare({ username = "bot@example.com" }))
    assert.equal("Basic " .. ngx.encode_base64("bot@example.com:s3cret"), request.request_headers.Authorization)
  end)

  it("keeps the session of the service away from the client", function()
    local request = call(prepare())
    request.header["Set-Cookie"] = "session=1"
    finish(request, 200)
    assert.is_nil(request.header["Set-Cookie"])

    request = helpers.context()
    request.header["Set-Cookie"] = "session=1"
    finish(request, 401)
    assert.equal("session=1", request.header["Set-Cookie"])
  end)

  describe("with OAuth 2.0", function()
    local requests, answer

    before_each(function()
      requests = {}
      answer = function() return { access_token = "t" .. #requests, expires_in = 3600 } end
      stub(soaig.http, "request", function(url, options)
        requests[#requests + 1] = { url = url, headers = options.headers, body = options.body, method = options.method }
        local document, status = answer()
        if not document then
          return nil, "timeout"
        end
        return { status = status or 200, body = type(document) == "table" and cjson.encode(document) or document }
      end)
    end)
    after_each(function() soaig.http.request:revert() end)

    local function oauth2(options)
      local config = {
        token_url = "https://id.test/token", client_id = "app:1", client_authentication = "header", scopes = {}, parameters = {},
      }
      for name, value in pairs(options or {}) do
        config[name] = value
      end
      return prepare({ oauth2 = config })
    end

    local function sent(conf, options)
      return call(conf, options).request_headers.Authorization
    end

    it("obtains a token and keeps it", function()
      local conf = oauth2()
      assert.equal("Bearer t1", sent(conf, { headers = { Authorization = "Bearer mine" } }))
      time = time + 3539
      assert.equal("Bearer t1", sent(conf))
      assert.same({ {
        url = "https://id.test/token", method = "POST", body = "grant_type=client_credentials",
        headers = {
          Accept = "application/json", ["Content-Type"] = "application/x-www-form-urlencoded",
          Authorization = "Basic " .. ngx.encode_base64("app%3A1:s3cret"),
        },
      } }, requests)
      time = time + 1
      assert.equal("Bearer t2", sent(conf))
    end)

    it("sends the secret and the other fields in the form", function()
      secrets.crm = "a&b"
      sent(oauth2({
        client_authentication = "body", scopes = { "read", "write" },
        parameters = { audience = "https://api.test/", grant_type = "password" },
      }))
      assert.equal("audience=https%3A%2F%2Fapi.test%2F&client_id=app%3A1&grant_type=client_credentials"
        .. "&scope=read%20write&client_secret=a%26b", requests[1].body)
      assert.is_nil(requests[1].headers.Authorization)
    end)

    it("keeps the token when the configuration changes, not when the application does", function()
      sent(oauth2())
      assert.equal("Bearer t1", sent(oauth2()))
      assert.equal("Bearer t2", sent(oauth2({ scopes = { "read" } })))
      assert.equal("Bearer t3", sent(oauth2({ client_id = "app2" })))
      local conf = oauth2()
      assert.equal("Bearer t1", sent(conf))
      secrets.crm = "new"
      assert.equal("Bearer t4", sent(conf))
    end)

    it("reads every form of lifetime", function()
      for _, case in ipairs({ { "100", 90 }, { cjson.null, 270 } }) do
        requests = {}
        answer = function() return { access_token = "t" .. #requests, expires_in = case[1] } end
        local conf = oauth2({ client_id = "app" .. case[2] })
        sent(conf)
        time = time + case[2] - 1
        assert.equal("Bearer t1", sent(conf))
        time = time + 1
        assert.equal("Bearer t2", sent(conf))
      end
    end)

    it("asks once for the requests that arrive together", function()
      local conf = oauth2()
      local real = answer
      answer = function()
        coroutine.yield()
        return real()
      end
      local other = ngx.thread.spawn(function() return sent(conf) end)
      assert.equal("Bearer t1", sent(conf))
      ngx.thread.wait(other)
      assert.equal(1, #requests)

      -- While one renews a token that is still valid, the others go on with it.
      time = time + 3540
      local first = ngx.thread.spawn(function() return sent(conf) end)
      assert.equal("Bearer t1", sent(conf))
      ngx.thread.wait(first)
      assert.equal("Bearer t2", sent(conf))
      assert.equal(2, #requests)
    end)

    it("uses the current token while the server of the tokens is down", function()
      local conf = oauth2()
      sent(conf)
      time = time + 3540
      answer = function() end
      local request = call(conf)
      assert.equal("Bearer t1", request.request_headers.Authorization)
      assert.matches("no token from https://id.test/token: timeout", request.logs[1].message)
      sent(conf)
      assert.equal(2, #requests)
      time = time + 60
      assert.equal(503, call(conf).exited)
      assert.equal(503, call(conf).exited)
      assert.equal(3, #requests)
      time = time + 5
      answer = function() return { access_token = "back" } end
      assert.equal("Bearer back", sent(conf))
    end)

    it("says why there is no token, and nothing that could be secret", function()
      for i, case in ipairs({
        { { error = "invalid_client", secret = "x" }, 401, "status 401, invalid_client" },
        { { error = "<b>s3cret</b>" }, 400, "status 400, no access token" },
        { "s3cret", 500, "status 500, no access token" },
        { { access_token = "a\nb" }, 200, "status 200, no access token" },
        { { access_token = "" }, 200, "status 200, no access token" },
      }) do
        answer = function() return case[1], case[2] end
        local request = call(oauth2({ client_id = "bad" .. i }))
        assert.equal(503, request.exited)
        assert.equal("upstream-auth: no token from https://id.test/token: " .. case[3], request.logs[1].message)
      end
    end)

    it("replaces a token that the service refuses", function()
      local conf = oauth2()
      finish(call(conf), 401)
      assert.equal("Bearer t1", sent(conf)) -- too young to blame the token
      time = time + 30
      finish(call(conf), 403)
      local late = call(conf)
      finish(late, 401)
      answer = function() end
      assert.equal("Bearer t1", sent(conf))
      assert.equal(2, #requests)
      _G.ngx = late
      finish(late, 401) -- does not ask again before the next try
      sent(conf)
      assert.equal(2, #requests)
      time = time + 5
      answer = function() return { access_token = "t3" } end
      assert.equal("Bearer t3", sent(conf))
      time = time + 30
      _G.ngx = late
      finish(late, 401) -- the answer to the former token
      assert.equal("Bearer t3", sent(conf))
      assert.equal(3, #requests)
    end)
  end)
end)
