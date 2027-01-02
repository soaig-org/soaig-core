local budgets = require "soaig.budgets"
local cjson = require "cjson.safe"
local findings = require "soaig.findings"
local soaig = require "soaig"

describe("soaig SDK", function()
  after_each(helpers.reset)

  it("sends the request to another path or another service", function()
    local services = { second = { name = "second" }, off = { name = "off", disabled = true }, calls = { name = "calls", grpc = true } }
    local ctx = helpers.context({ path = "/llm/v1/chat", prefix_length = 4, strip_path = true, services = services }).ctx.soaig
    soaig.request.set_path("/chat")
    assert.equal("/llm/chat", ctx.path)
    for _, name in ipairs({ "none", "off", "calls" }) do
      assert.is_false(soaig.request.set_service(name))
    end
    assert.equal("orders", ctx.service.name)
    assert.is_true(soaig.request.set_service("second"))
    assert.equal("second", ctx.service.name)
  end)

  it("calls another service", function()
    local http = require "resty.http"
    local new = http.new
    local connected, sent
    http.new = function()
      return {
        parse_uri = new().parse_uri, set_timeout = function() end, set_keepalive = function() end,
        connect = function(_, options) connected = options return true end,
        request = function(_, request)
          sent = request
          return { status = 200, headers = {}, read_body = function() return "hello" end }
        end,
      }
    end
    helpers.context({ services = {
      off = { name = "off", disabled = true }, empty = { name = "empty", targets = {} },
      second = {
        name = "second", scheme = "https", host = "api.example.com", host_header = "api.example.com:8443", path = "/v1",
        targets = { { host = "127.0.0.1", port = 8443 } },
      },
    } })
    local response = soaig.service.call("second", "/chat?a=1", { method = "POST", headers = { ["X-A"] = "1" }, body = "hi" })
    local _, off = soaig.service.call("off", "/", {})
    local _, empty = soaig.service.call("empty", "/", {})
    http.new = new
    assert.equal("hello", response.body)
    assert.same({ "https", "127.0.0.1", 8443, "api.example.com" },
      { connected.scheme, connected.host, connected.port, connected.ssl_server_name })
    assert.same({ "POST", "/v1/chat?a=1", "hi" }, { sent.method, sent.path, sent.body })
    assert.same({ Host = "api.example.com:8443", ["X-A"] = "1", ["User-Agent"] = "soaig" }, sent.headers)
    assert.matches("is turned off", off)
    assert.matches("has no target", empty)
  end)

  it("gives each plugin its own state", function()
    helpers.context()
    soaig.state("a").x = 1
    assert.equal(1, soaig.state("a").x)
    assert.is_nil(soaig.state("b").x)
  end)

  it("reads the request", function()
    helpers.context({
      method = "POST", path = "/a", headers = { ["X-One"] = "1", ["X-Many"] = { "a", "b" } },
      args = { one = "1", many = { "a", "b" }, flag = true },
    })
    assert.equal("POST", soaig.request.method())
    assert.equal("/a", soaig.request.path())
    assert.equal("192.0.2.1", soaig.request.ip())
    assert.equal("1", soaig.request.header("x-one"))
    assert.equal("a", soaig.request.header("X-Many"))
    assert.is_nil(soaig.request.header("X-None"))
    assert.equal("1", soaig.request.query("one"))
    assert.equal("a", soaig.request.query("many"))
    assert.is_nil(soaig.request.query("flag"))
  end)

  it("tells which address the client called", function()
    helpers.context({ uri = "/a%2Fb?c=1", var = { soaig_client_scheme = "https", soaig_forwarded_port = "8443" } })
    ngx.ctx.soaig.host = "shop.test"
    assert.same({ "https", "shop.test", 8443, "/a%2Fb?c=1" },
      { soaig.request.scheme(), soaig.request.host(), soaig.request.port(), soaig.request.uri() })
  end)

  it("summarizes the request with a path that is always text", function()
    helpers.context({ path = "/caf\255/%2F" })
    assert.equal("/caf%FF/%2F", soaig.request.summary().path)
  end)

  it("changes the request", function()
    local request = helpers.context({ headers = { A = "1" }, args = { key = "s", other = "o" } })
    soaig.request.set_header("B", "2")
    soaig.request.clear_header("a")
    soaig.request.clear_query("key")
    assert.same({ B = "2" }, request.request_headers)
    assert.same({ other = "o" }, ngx.req.get_uri_args())
  end)

  it("gives the request line as it came", function()
    helpers.context({ var = { request = "GET /a%2Fb?c=%27 HTTP/1.1" } })
    assert.equal("GET /a%2Fb?c=%27 HTTP/1.1", soaig.request.line())
  end)

  it("gives the country of the client once a plugin found it", function()
    helpers.context()
    assert.is_nil(soaig.request.country())
    soaig.request.annotate("country", "FR")
    assert.equal("FR", soaig.request.country())
    soaig.request.annotate("country", "XX")
    assert.is_nil(soaig.request.country())
  end)

  it("takes the address of the client from a plugin", function()
    local request = helpers.context({ var = { remote_addr = "192.0.2.1", realip_remote_addr = "198.51.100.1" } })
    assert.is_true(soaig.request.set_ip("2001:db8::1"))
    assert.equal("2001:db8::1", soaig.request.ip())
    assert.equal("2001:db8::1", soaig.request.summary().client)
    assert.equal("2001:db8::1", request.var.soaig_client_ip)
    assert.equal("198.51.100.1", soaig.request.peer_ip())
  end)

  it("keeps the address of the client when a plugin gives something else", function()
    helpers.context()
    assert.is_false(soaig.request.set_ip("192.0.2.1, 192.0.2.2"))
    assert.equal("192.0.2.1", soaig.request.ip())
  end)

  it("remembers which headers and parameters hold a secret", function()
    helpers.context()
    assert.is_false(soaig.request.is_secret("X-Token"))
    soaig.request.mark_secret("X-Token")
    assert.is_true(soaig.request.is_secret("x-token"))
    assert.is_false(soaig.request.is_secret("X-Other"))
  end)

  it("gives each plugin its own memory", function()
    helpers.request()
    local mine, other = soaig.memory("mine"), soaig.memory("other")
    assert.equal(2, mine.add("hits", 2, 60))
    assert.equal(5, mine.add("hits", 3, 60))
    other.add("hits", 1, 60)
    assert.equal(5, mine.get("hits"))
    assert.is_nil(mine.get("misses"))
    assert.same({ "hits" }, mine.keys())
  end)

  it("adds the findings of the plugins to the summary", function()
    helpers.context()
    soaig.request.annotate("waf", { score = 5 })
    soaig.request.annotate("other", true)
    local summary = soaig.request.summary()
    assert.same({ score = 5 }, summary.waf)
    assert.is_true(summary.other)
    assert.equal("GET", summary.method)
  end)

  it("tells which services failed", function()
    local request = helpers.context()
    assert.is_nil(soaig.request.failures())
    request.ctx.soaig.failures = { { service = "first", status = 503 } }
    assert.same({ { service = "first", status = 503 } }, soaig.request.failures())
    assert.same(soaig.request.failures(), soaig.request.summary().failures)
  end)

  it("measures the body", function()
    local function size(options)
      helpers.context(options)
      return soaig.request.body_size()
    end
    local chunked = { http_transfer_encoding = "chunked" }
    local file = helpers.write("123456")
    assert.equal(7, size({ var = { http_content_length = "7" } }))
    assert.equal(0, size({}))
    assert.equal(3, size({ var = chunked, body = "abc" }))
    assert.equal(6, size({ var = chunked, body_file = file }))
    assert.equal(0, size({ http_version = 2 }))
    assert.is_nil(size({ http_version = 2, read_body = function() error("unknown length") end }))
    os.remove(file)
  end)

  it("cannot tell the size of a gRPC call, nor read it", function()
    helpers.context({ http_version = 2, var = { http_content_type = "application/grpc", http_content_length = "7" }, body = "abc" })
    assert.is_nil(soaig.request.body_size())
    assert.is_nil(soaig.request.body())
  end)

  it("ends a gRPC call with an error of the protocol", function()
    local function exit(...)
      local request = helpers.context({ http_version = 2, var = { http_content_type = "application/grpc" } })
      soaig.response.exit(...)
      return request
    end
    local request = exit(401, { error = { code = "unauthorized", message = "No." } }, { ["WWW-Authenticate"] = "Key" })
    assert.equal(200, request.exited)
    assert.is_true(request.headers_sent)
    assert.equal("No.", request.header["grpc-message"])
    assert.equal("Key", request.header["WWW-Authenticate"])
    assert.equal(14, exit(503, "text").header["grpc-status"])
    assert.equal(204, exit(204).exited)
  end)

  it("reads the start of the body", function()
    local function read(options, length)
      options.var = { http_content_length = length or "6" }
      helpers.context(options)
      return { soaig.request.body(3) }
    end
    local file, empty = helpers.write("123456"), helpers.write("")
    assert.same({ "abc", false }, read({ body = "abc" }))
    assert.same({ "abc", true }, read({ body = "abcd" }))
    assert.same({ "123", true }, read({ body_file = file }))
    assert.same({ "", false }, read({ body_file = empty }))
    assert.same({}, read({ body_file = "/does/not/exist" }))
    assert.same({}, read({}))
    local function forbidden() error("the body must not be read") end
    assert.same({}, read({ body = "abc", read_body = forbidden }, "1001"))
    assert.same({}, read({ read_body = forbidden }, "0"))
    os.remove(file)
    os.remove(empty)
  end)

  it("reads and replaces the whole body", function()
    helpers.context({ var = { http_content_length = "4" }, body = "abcd" })
    assert.equal("abcd", soaig.request.body())
    soaig.request.set_body("other")
    assert.equal("other", ngx.req.get_body_data())
  end)

  it("hides the client from the upstream", function()
    local request = helpers.context()
    soaig.request.hide_client()
    assert.equal("1", request.var.soaig_hide_client)
  end)

  it("reads the secrets of the workspace of the route", function()
    local secrets = require "soaig.secrets"
    helpers.context()
    stub(secrets, "get", function(workspace, name) return workspace .. "/" .. name end)
    assert.equal("default/openai", soaig.secrets.get("openai"))
    secrets.get:revert()
  end)

  it("tells what the request asks a model", function()
    helpers.context()
    assert.is_nil(soaig.llm.call())
    soaig.llm.start({ operation = "chat", format = "openai", model = "m" })
    assert.equal("m", soaig.llm.call().model)
    assert.same({ operation = "chat", format = "openai", model = "m" }, soaig.request.summary().llm)
    soaig.llm.call().usage = { input = 5, cached_input = 2, cache_write = 1, output = 3 }
    assert.same({
      operation = "chat", format = "openai", model = "m",
      input_tokens = 5, cached_input_tokens = 2, cache_write_tokens = 1, output_tokens = 3,
    }, soaig.request.summary().llm)
    soaig.llm.start({})
    assert.is_nil(soaig.request.summary().llm)
  end)

  it("refuses a call to a model as the providers do", function()
    local request = helpers.context()
    soaig.llm.refuse(429, "too_much", "No.", { ["Retry-After"] = 5 })
    assert.equal(429, request.exited)
    assert.equal("false", request.header["X-Should-Retry"])
    assert.equal(5, request.header["Retry-After"])
    assert.same({ type = "error", error = { type = "rate_limit_error", code = "too_much", message = "No." } },
      cjson.decode(request.body()))
    request = helpers.context()
    soaig.llm.refuse(503, "none", "No.")
    assert.equal("api_error", cjson.decode(request.body()).error.type)
  end)

  it("gives the whole message", function()
    local request = helpers.context({ headers = { ["X-A"] = "1" }, args = { b = "2" }, response_headers = { ["X-C"] = "3" } })
    request.arg[1] = "part"
    assert.equal("1", soaig.request.headers()["x-a"])
    assert.same({ b = "2" }, soaig.request.queries())
    assert.equal("3", soaig.response.headers()["x-c"])
    assert.equal("part", soaig.response.chunk())
    assert.is_false(soaig.response.last_chunk())
    soaig.response.set_chunk("other")
    request.arg[2] = true
    assert.equal("other", request.arg[1])
    assert.is_true(soaig.response.last_chunk())
  end)

  it("adds response headers", function()
    local request = helpers.context({ status = 201 })
    soaig.response.set_header("A", "1")
    for _, value in ipairs({ "x", "y", "z" }) do
      soaig.response.add_header("Vary", value)
    end
    assert.same({ A = "1", Vary = { "x", "y", "z" } }, request.header)
    assert.equal(201, soaig.response.status())
  end)

  it("ends a request with a document, a text or nothing", function()
    local request = helpers.context()
    soaig.response.error(403, "forbidden", "No.", { ["X-A"] = "1" })
    assert.equal(403, request.exited)
    assert.is_true(request.ctx.soaig.exited)
    assert.equal("1", request.header["X-A"])
    assert.same({ error = { code = "forbidden", message = "No." } }, cjson.decode(request.body()))
    assert.equal(#request.body(), request.header["Content-Length"])

    request = helpers.context()
    soaig.response.exit(200, "text")
    assert.equal("text\n", request.body())
    request = helpers.context()
    soaig.response.exit(503)
    assert.equal(0, request.header["Content-Length"])
    assert.is_true(request.headers_sent)
    request = helpers.context()
    soaig.response.exit(204)
    assert.is_nil(request.header["Content-Length"])
  end)

  it("answers in place of the service, byte for byte", function()
    local request = helpers.context()
    soaig.response.replay(301, { location = "/new", ["x-a"] = { "1", "2" } }, "body")
    assert.equal(301, request.status)
    assert.equal(301, request.exited)
    assert.is_true(request.ctx.soaig.exited)
    assert.equal("body", request.body())
    assert.same({ location = "/new", ["x-a"] = { "1", "2" }, ["Content-Length"] = 4 }, request.header)
  end)

  describe("rewrite", function()
    --- A request to /orders/mcp, on the route /orders.
    local function on_route(options)
      local request = helpers.context({ path = "/orders/mcp", method = "POST", body = "{}", args = { a = "b" } })
      local ctx = request.ctx.soaig
      ctx.route.strip_path, ctx.route.paths, ctx.prefix_length = true, { "/orders" }, 7
      for name, value in pairs(options or {}) do
        ctx.route[name] = value
      end
      local admin = { name = "admin", paths = { "/orders/admin" } }
      ctx.snapshot.router = require("soaig.router").new({ ctx.route, admin })
      return request
    end

    it("replaces the request that goes to the service", function()
      local request = on_route()
      assert.equal("/mcp", soaig.request.route_path())
      assert.is_true(soaig.request.rewrite({ method = "PUT", path = "/42", query = { c = "d" }, body = "[]" }))
      assert.equal("/42", soaig.request.route_path())
      assert.equal("/orders/42", soaig.request.path())
      assert.equal(ngx.HTTP_PUT, request.req.get_method())
      assert.same({ c = "d" }, request.req.get_uri_args())
      assert.equal("[]", request.req.get_body_data())
    end)

    it("removes the query and the body", function()
      local request = on_route()
      assert.is_true(soaig.request.rewrite({ method = "GET", path = "/" }))
      assert.same({}, request.req.get_uri_args())
      assert.equal("", request.req.get_body_data())
    end)

    it("never reaches what the route does not serve", function()
      on_route()
      assert.is_nil(soaig.request.rewrite({ method = "GET", path = "/admin/users" }))
      assert.equal("/orders/mcp", soaig.request.path())
      assert.is_false(soaig.route.serves("GET", "/../secret"))
      on_route({ methods = { "POST" } })
      assert.is_false(soaig.route.serves("GET", "/42"))
      on_route({ paths = { "/orders", "/orders/old" } })
      assert.is_false(soaig.route.serves("GET", "/old/42"))
    end)

    it("keeps the path of the service when the route does", function()
      on_route({ strip_path = false })
      assert.is_true(soaig.route.serves("GET", "/orders/42"))
      assert.is_false(soaig.route.serves("GET", "/customers"))
    end)

    it("names the root of a route", function()
      on_route().ctx.soaig.path = "/orders"
      assert.equal("/", soaig.request.route_path())
    end)
  end)

  it("changes the response as it goes", function()
    local request = helpers.context()
    request.arg = { "a", true }
    soaig.response.set_chunk("b")
    soaig.response.set_status(201)
    assert.equal("b", soaig.response.chunk())
    assert.is_true(soaig.response.last_chunk())
    assert.equal(201, soaig.response.status())
  end)

  it("describes the route and its service", function()
    local request = helpers.context()
    assert.same({ id = "r1", name = "orders", workspace = "default" }, soaig.route.get())
    assert.equal("s1", soaig.service.get().id)
    request.ctx.soaig.route = nil
    assert.is_nil(soaig.route.get())
  end)

  it("authenticates a consumer of the same workspace", function()
    local request = helpers.context({
      consumers = {
        { id = "c1", name = "app", workspace = "default", groups = { "a", "b" } },
        { id = "c2", name = "other", workspace = "team" },
      },
    })
    assert.is_nil(soaig.consumer.get())
    assert.is_false(soaig.consumer.in_group("a"))
    assert.is_nil(soaig.consumer.authenticate("c0"))
    assert.is_nil(soaig.consumer.authenticate("c2"))
    assert.equal("app", soaig.consumer.authenticate("c1", { name = "k" }).name)
    assert.equal("a,b", request.var.soaig_consumer_groups)
    assert.is_true(soaig.consumer.in_group("b"))
    assert.is_false(soaig.consumer.in_group("c"))
    request.ctx.soaig.route = nil
    soaig.consumer.authenticate("c2")
    assert.equal("", request.var.soaig_consumer_groups)
  end)

  it("finds credentials", function()
    helpers.context({ credentials = { jwt = { a = { consumer = "c1" } } } })
    assert.equal("c1", soaig.credentials.find("jwt", "a").consumer)
    assert.is_nil(soaig.credentials.find("none", "a"))
  end)

  it("only accepts the credentials that open this workspace now", function()
    helpers.context({
      consumers = { { id = "c1", workspace = "default" }, { id = "c2", workspace = "other" } },
      credentials = { ["key-auth"] = {
        valid = { consumer = "c1", expires_at = ngx.time() + 60 }, expired = { consumer = "c1", expires_at = ngx.time() },
        elsewhere = { consumer = "c2" }, orphan = { consumer = "c3" },
      } },
    })
    assert.is_true(soaig.credentials.is_valid("key-auth", "valid"))
    for _, name in ipairs({ "expired", "elsewhere", "orphan", "unknown" }) do
      assert.is_false(soaig.credentials.is_valid("key-auth", name), name)
    end
    assert.is_nil(soaig.consumer.get())
  end)

  it("knows when a plugin accepted the credential of the client", function()
    helpers.context({ consumers = { { id = "c1", name = "app", workspace = "default" } } })
    assert.is_false(soaig.credentials.accepted())
    soaig.consumer.authenticate("c1")
    assert.is_true(soaig.credentials.accepted())
    local request = helpers.context()
    soaig.credentials.accept({ name = "jwt" })
    assert.is_true(soaig.credentials.accepted())
    assert.is_nil(soaig.consumer.get())
    assert.is_nil(request.var.soaig_consumer_id)
  end)

  it("keeps what the client presented", function()
    helpers.context({ consumers = { { id = "c1", name = "app", workspace = "default" } } })
    assert.is_nil(soaig.credentials.proof())
    soaig.credentials.accept({ name = "jwt", proof = "a.b.c" })
    assert.equal("a.b.c", soaig.credentials.proof())
    soaig.consumer.authenticate("c1", { name = "jwt", proof = "d.e.f" })
    assert.equal("d.e.f", soaig.credentials.proof())
  end)

  it("describes a suspicious request to the portal", function()
    local request = helpers.context({ path = "/caf\233", consumer = { name = "app" }, var = { request_id = "42" } })
    local rules = { { id = 1, message = "SQL", fields = { "ARGS:a" } } }
    soaig.findings.record({ _id = "p1" }, { finding = "attack", refused = true, score = 5, rules = rules })
    findings.flush()
    local found = findings.report({ routes = { request.ctx.soaig.route } }).requests[1]
    assert.same({ "p1", "attack", true, 5, rules }, { found.plugin_id, found.finding, found.refused, found.score, found.rules })
    assert.same({ "42", "GET", "/caf%E9", "192.0.2.1", "app" },
      { found.request_id, found.method, found.path, found.client, found.consumer })
  end)

  it("tells the country of a suspicious client when a plugin found it", function()
    local countries = {}
    for i, country in ipairs({ "FR", false, "a country" }) do
      local request = helpers.context({ lifted_bans = {} })
      if country then
        soaig.request.annotate("country", country)
      end
      soaig.findings.record({ _id = "p1" }, { finding = "attack", rules = {} })
      findings.flush()
      countries[i] = {
        findings.report({ routes = { request.ctx.soaig.route } }).requests[1].country or "none",
        soaig.bans.find(soaig.addresses.parse("192.0.2.1")).country or "none",
      }
      helpers.reset()
    end
    assert.same({ { "FR", "FR" }, { "none", "none" }, { "none", "none" } }, countries)
  end)

  it("describes the budget of a consumer to the Admin API", function()
    local conf = { _id = "p1", budgets = { { window = "day", tokens = 100 } } }
    local consumer = { id = "c1", name = "ann", workspace = "default" }
    local snapshot = { consumers = { c1 = consumer }, plugins = { p1 = conf } }
    local budget = { index = 1, counter = "k", resets_at = ngx.time() + 60 }
    helpers.context()
    soaig.budgets.track(conf, budget)
    budgets.flush()
    assert.same({}, budgets.report(snapshot))
    helpers.context({ consumer = consumer })
    soaig.budgets.track(conf, budget)
    budgets.flush()
    local found = budgets.report(snapshot)[1]
    assert.same({ "ann", "p1", "day", 100, budget.resets_at }, { found.consumer, found.plugin_id, found.window, found.limit, found.resets_at })
  end)

  it("hashes", function()
    local expected = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
    assert.equal(expected, soaig.crypto.sha256("abc"))
    assert.equal(expected, soaig.crypto.sha256("abc"))
  end)

  it("logs", function()
    local request = helpers.context()
    soaig.log.warn("a", 1)
    assert.same({ level = ngx.WARN, message = "a1" }, request.logs[1])
  end)
end)
