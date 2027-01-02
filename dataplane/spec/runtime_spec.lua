local cjson = require "cjson.safe"
local soaig = require "soaig"

describe("runtime", function()
  local runtime, config, balancer, snapshot, real_current, real_prepare, seen

  local function step(name, run, options)
    options = options or {}
    return { name = name, run = run, config = not options.only_consumer and { from = "default" } or nil, by_consumer = options.by_consumer }
  end

  before_each(function()
    package.loaded["ngx.balancer"] = {}
    runtime = helpers.fresh("soaig.runtime")
    config = require "soaig.config"
    balancer = require "soaig.balancer"
    real_current, real_prepare = config.current, balancer.prepare
    seen = {}
    require("soaig.body").init("10", "100")
    local service = { id = "s1", workspace = "default", name = "orders", path = "/v1", scheme = "https", host = "api.local", host_header = "api.local:444" }
    local route = { service = service, strip_path = true, plan = {} }
    snapshot = {
      global_plan = {}, service = service, route = route,
      router = { match = function(_, host, path) seen.host = host if path:find("^/orders") then return route, 7 end end },
    }
    config.current = function() return snapshot end
    balancer.prepare = function() return true end
  end)

  after_each(function()
    config.current, balancer.prepare = real_current, real_prepare
    package.loaded["ngx.balancer"], package.loaded["soaig.balancer"] = nil, nil
    helpers.reset()
  end)

  local function call(uri, options)
    options = options or {}
    options.uri = uri
    options.var = options.var or { host = "API.com", http_host = "API.com:8000" }
    local request = helpers.request(options)
    runtime.access()
    return request
  end

  local function code(request)
    return cjson.decode(request.body()).error.code
  end

  it("lists the allowed plugins", function()
    assert.equal(14, #runtime.allowed_plugins(nil))
    assert.same({ "mine" }, runtime.allowed_plugins(" mine, mine "))
    assert.equal(15, #runtime.allowed_plugins("bundled,mine,acl"))
    for value, expected in pairs({ [""] = false, bundled = false, ["bundled,installed"] = true }) do
      assert.equal(expected, select(2, runtime.allowed_plugins(value)))
    end
    assert.is_true(select(2, runtime.allowed_plugins(nil)))
    assert.is_false(select(3, runtime.allowed_plugins(nil)))
    assert.is_true(select(3, runtime.allowed_plugins("bundled, uploaded")))
  end)

  it("starts", function()
    config.current = real_current
    local request = helpers.request()
    request.worker = { id = function() return 0 end, pid = function() return 1 end, count = function() return 1 end }
    runtime.init()
    runtime.init_worker()
    assert.equal("acl", require("soaig.plugins").get("acl").name)
  end)

  it("reads the certificates of the control plane", function()
    local getenv = os.getenv
    local settings = { SOAIG_SNAPSHOT = "/data/snapshot.json" }
    rawset(os, "getenv", function(name) return settings[name] end)
    local alone = runtime.received_certificates()
    settings.SOAIG_CONTROL_PLANE = "a:1"
    local linked = runtime.received_certificates()
    rawset(os, "getenv", getenv)
    assert.is_nil(alone)
    assert.equal("/data/certificates.json", linked)
  end)

  describe("every second", function()
    local metrics, plugins, real_flush, real_every_second, called

    before_each(function()
      metrics, plugins = require "soaig.metrics", require "soaig.plugins"
      real_flush, real_every_second = metrics.flush, plugins.every_second
      called = 0
      plugins.every_second = function() called = called + 1 end
    end)

    after_each(function()
      metrics.flush, plugins.every_second = real_flush, real_every_second
    end)

    it("shares what the worker counted, then lets the plugins do the same", function()
      helpers.request()
      metrics.inc("hits_total", "")
      runtime.flush()
      assert.matches("hits_total 1", metrics.render())
      assert.equal(1, called)
    end)

    it("shares the other counts when one fails", function()
      local request = helpers.request()
      metrics.flush = function() error("no memory") end
      runtime.flush()
      assert.equal(1, called)
      assert.matches("counts not shared: .*no memory", request.logs[#request.logs].message)
    end)
  end)

  it("counts the last costs, and leaves them to the agent if there is one", function()
    local costs = require "soaig.costs"
    local folder, real_exit = nil, costs.exit_worker
    costs.exit_worker = function(value) folder = value end
    runtime.exit_worker()
    assert.is_nil(folder)
    local getenv = os.getenv
    rawset(os, "getenv", function(name) return ({ SOAIG_CONTROL_PLANE = "a:1", SOAIG_SNAPSHOT = "/data/snapshot.json" })[name] end)
    runtime.exit_worker()
    rawset(os, "getenv", getenv)
    costs.exit_worker = real_exit
    assert.equal("/data", folder)
  end)

  it("answers the authority that signs the certificates before any plugin", function()
    local certificates = require "soaig.certificates"
    local real = certificates.proof
    certificates.proof = function(host, path) return host .. path end
    snapshot.global_plan = { step("key-auth", function() soaig.response.exit(401) end) }
    local request = call("/.well-known/acme-challenge/x")
    certificates.proof = real
    assert.equal(200, request.exited)
    assert.equal("api.com/.well-known/acme-challenge/x\n", request.body())
  end)

  it("proxies to the service", function()
    local request = call("/orders/1?a=b", { var = { host = "API.com", args = "a=b" } })
    assert.is_nil(request.exited)
    assert.equal("api.com", seen.host)
    assert.equal("/v1/1?a=b", request.var.soaig_uri)
    assert.equal("https", request.var.soaig_scheme)
    assert.equal("api.local", request.var.soaig_upstream_name)
    assert.equal("api.local:444", request.var.soaig_upstream_host)
  end)

  describe("with a service that replaces the first", function()
    local ctx, changed

    before_each(function()
      changed = 0
      local second = { id = "s2", workspace = "default", name = "second", path = "/v2", scheme = "http", host = "b.local", host_header = "b.local" }
      snapshot.service_names = { default = { second = second } }
      snapshot.route.workspace = "default"
      snapshot.route.plan = { access = { step("llm", function()
        require("soaig").request.fall_back({ { service = "second", change = function() changed = changed + 1 end } })
      end) } }
    end)

    --- The request as nginx sends it to @fallback.
    local function fail_with(request, upstream_status)
      ctx, request.ctx.soaig, request.moved_to = request.ctx.soaig, nil, nil
      request.var.upstream_status = upstream_status
      request.header["WWW-Authenticate"] = "Bearer"
      runtime.fall_back()
    end

    it("goes on after a failure", function()
      local request = call("/orders/1", { var = { host = "api.com", request_id = "a" } })
      assert.equal("@watched", request.moved_to)
      assert.equal("/v1/1", request.var.soaig_uri)
      fail_with(request, "502, 401")
      assert.is_nil(request.moved_to)
      assert.equal(ctx, request.ctx.soaig)
      assert.equal("http", request.var.soaig_scheme)
      assert.equal("b.local", request.var.soaig_upstream_host)
      assert.equal("/v2/1", request.var.soaig_uri)
      assert.is_nil(request.header["WWW-Authenticate"])
      assert.same({ { service = "orders", status = 401 } }, ctx.failures)
      assert.equal(1, changed)
      runtime.log()
      runtime.resume_watched()
      assert.is_nil(request.ctx.soaig)
    end)

    it("counts a failure without status as an unreachable service", function()
      local request = call("/orders/1", { var = { host = "api.com", request_id = "a" } })
      fail_with(request, nil)
      assert.equal(502, ctx.failures[1].status)
    end)

    it("goes on when the first has no address", function()
      balancer.prepare = function(to) return to.service.name == "second", "unknown host" end
      local request = call("/orders/1", { var = { host = "api.com", request_id = "a" } })
      assert.is_nil(request.moved_to)
      assert.is_nil(request.exited)
      assert.equal("/v2/1", request.var.soaig_uri)

      balancer.prepare = function() return nil, "unknown host" end
      request = call("/orders/1", { var = { host = "api.com", request_id = "a" } })
      assert.equal(503, request.exited)
      assert.equal("upstream_unavailable", code(request))
    end)
  end)

  it("keeps the path and the host on demand", function()
    snapshot.route.strip_path, snapshot.route.preserve_host = false, true
    local request = call("/orders/1", { var = { host = "api.com", http_host = "API.com:8000", args = "" } })
    assert.equal("/v1/orders/1", request.var.soaig_uri)
    assert.equal("API.com:8000", request.var.soaig_upstream_host)
  end)

  it("sends the host of the service when the client names none", function()
    snapshot.route.preserve_host = true
    for _, http_host in ipairs({ false, "" }) do
      local request = call("/orders/1", { var = { host = "_", http_host = http_host or nil } })
      assert.equal("api.local:444", request.var.soaig_upstream_host)
    end
  end)

  it("refuses a request that names two hosts", function()
    local function status(host, http_host)
      return call("/orders", { var = { host = host, http_host = http_host } }).exited
    end
    assert.equal(400, status("public.test", "admin.test"))
    assert.equal(400, status("public.test", "admin.test:80"))
    assert.equal(400, status("[::1]", "[::2]:80"))
    assert.is_nil(status("public.test", "Public.test.:80"))
    assert.is_nil(status("[::1]", "[::1]"))
    assert.is_nil(status("[::1]", "[::1]:80"))
  end)

  it("refuses a body too large for the service", function()
    local function status(size)
      return call("/orders", { var = { http_content_length = size } }).exited
    end
    assert.is_nil(status("10"))
    assert.equal(413, status("11"))
    snapshot.service.max_body_size = 20
    assert.is_nil(status("20"))
    assert.equal(413, status("21"))
  end)

  it("does not read the body of a client that a plugin refuses", function()
    snapshot.route.plan.access = { step("closed", function() require("soaig").response.error(403, "forbidden", "No.") end) }
    local request = call("/orders", { http_version = 2, var = {}, read_body = function() error("read") end })
    assert.equal(403, request.exited)
  end)

  it("refuses the requests of what is turned off, before the plugins of the route", function()
    snapshot.route.plan.access = { step("key-auth", function() seen.plugin = true end) }
    for _, part in ipairs({ "route", "service" }) do
      snapshot.route.disabled = part
      local request = call("/orders")
      assert.equal(503, request.exited)
      assert.equal(part .. "_disabled", code(request))
    end
    assert.is_nil(seen.plugin)
  end)

  describe("with mutual TLS", function()
    local mtls, real

    before_each(function()
      mtls, real = require "soaig.mtls", {}
      for name, value in pairs(mtls) do real[name] = value end
    end)
    after_each(function()
      for name, value in pairs(real) do mtls[name] = value end
    end)

    it("refuses a client before it tells what is turned off", function()
      snapshot.route.client_rule, snapshot.route.disabled = "rule", "route"
      mtls.refuse = function(rule) seen.rule = rule return 421, "misdirected_request", "No." end
      local request = call("/orders")
      assert.equal(421, request.exited)
      assert.equal("misdirected_request", code(request))
      assert.equal("rule", seen.rule)
      mtls.refuse = function() end
      assert.equal("route_disabled", code(call("/orders")))
    end)

    it("does not call a service without the certificate to show", function()
      snapshot.service.client_certificate = "partner"
      local request = call("/orders")
      assert.equal(503, request.exited)
      assert.equal("upstream_unavailable", code(request))
      assert.matches("client certificate partner is missing", request.logs[#request.logs].message)
    end)

    it("finds what must sign the target of a health check", function()
      local trust = {}
      snapshot.checked_upstreams = { { id = "u1", trust = trust } }
      helpers.request().var.http_x_soaig_upstream = "u1"
      runtime.check_target()
      assert.equal(trust, ngx.ctx.soaig.service.trust)
      local request = helpers.request()
      runtime.check_target()
      assert.equal(503, request.exited)
    end)

    it("takes part in the handshakes", function()
      local certificates = require "soaig.certificates"
      local choose = certificates.choose
      certificates.choose = function() seen.chosen = true end
      mtls.ask = function(value) seen.asked = value end
      mtls.verify_service = function(ctx) seen.ctx = ctx end
      helpers.request()
      ngx.ctx.soaig = "ctx"
      runtime.certificate()
      runtime.verify_service()
      certificates.choose = choose
      assert.is_true(seen.chosen)
      assert.equal(snapshot, seen.asked)
      assert.equal("ctx", seen.ctx)
    end)
  end)

  it("answers when it cannot proxy", function()
    local request = call("/none")
    assert.equal(404, request.exited)
    assert.equal("route_not_found", code(request))
    balancer.prepare = function() return nil, "no target" end
    request = call("/orders")
    assert.equal(503, request.exited)
    assert.equal("upstream_unavailable", code(request))
    snapshot = nil
    request = call("/orders")
    assert.equal("no_configuration", code(request))
  end)

  it("stops when a plugin answers", function()
    local after = false
    snapshot.route.plan.access = {
      step("deny", function() soaig.response.error(403, "forbidden", "No.") end),
      step("next", function() after = true end),
    }
    local request = call("/orders")
    assert.equal(403, request.exited)
    assert.is_false(after)
    snapshot.global_plan.rewrite = snapshot.route.plan.access
    assert.equal(403, call("/none").exited)
  end)

  it("blocks the request when an access plugin crashes", function()
    snapshot.route.plan.access = { step("broken", function() error("boom") end) }
    local request = call("/orders")
    assert.equal(500, request.exited)
    assert.equal("internal_error", code(request))
    assert.matches("plugin broken failed in access: .*boom", request.logs[1].message)
  end)

  it("keeps the requests that somebody watches", function()
    local live = require "soaig.live"
    live.exchange('[{"id":"all"}]')
    runtime.flush()
    call("/orders")
    runtime.log()
    local requests = live.exchange("[]")
    runtime.flush()
    assert.equal(1, #requests)
    assert.matches('"path":"\\/orders"', requests[1])
  end)

  it("lets the response pass when a later plugin crashes", function()
    snapshot.route.plan.log = { step("broken", function() error("boom") end) }
    local request = call("/orders")
    runtime.log()
    assert.is_nil(request.exited)
    assert.matches("failed in log", request.logs[1].message)
  end)

  it("chooses the configuration of the consumer", function()
    local used
    local run = function(conf) used = conf.from end
    snapshot.route.plan.log = { step("p", run, { by_consumer = { c1 = { from = "consumer" } } }) }
    local request = call("/orders")
    runtime.log()
    assert.equal("default", used)
    request.ctx.soaig.consumer = { id = "c1" }
    runtime.log()
    assert.equal("consumer", used)

    used = nil
    snapshot.route.plan.log = { step("p", run, { only_consumer = true, by_consumer = { c2 = {} } }) }
    runtime.log()
    assert.is_nil(used)
  end)

  describe("response phases", function()
    it("run the plugins of the route", function()
      local phases = {}
      for _, phase in ipairs({ "header_filter", "body_filter" }) do
        snapshot.route.plan[phase] = { step("p", function() phases[#phases + 1] = phase end) }
      end
      call("/orders")
      runtime.header_filter()
      runtime.body_filter()
      assert.same({ "header_filter", "body_filter" }, phases)
    end)

    it("fall back to the global plugins", function()
      local ran = false
      snapshot.global_plan.log = { step("p", function() ran = true end) }
      call("/none")
      runtime.log()
      assert.is_true(ran)
    end)

    it("name the server of a session, when it answered", function()
      local target = { host = "a", port = 80 }
      snapshot.route.service.session = require("soaig.sessions").compile("u1", { target })
      local function cookie_after(change)
        local request = call("/orders")
        request.ctx.soaig.target, request.ctx.soaig.address = target, "1.1.1.1"
        change(request)
        runtime.header_filter()
        return request.header["Set-Cookie"], request.ctx.soaig.session
      end
      local cookie = cookie_after(function(request) request.var.upstream_header_time = "0.1" end)
      assert.matches("^soaig_server_", cookie)
      assert.is_nil(cookie_after(function() end))
      -- The client has it already.
      assert.is_nil(cookie_after(function(request)
        request.var.upstream_header_time = "0.1"
        request.ctx.soaig.session = cookie:match("=(%x+)")
      end))
    end)

    it("stop counting the request on its server", function()
      local counters = require "soaig.counters"
      local request = call("/orders")
      request.ctx.soaig.counted = counters.enter("load:x", 1)
      runtime.log()
      assert.equal(0, counters.in_progress("load:x"))
    end)

    it("turn nginx errors into documents", function()
      local request = call("/orders")
      request.status = 502
      request.header["Content-Length"] = 12
      runtime.header_filter()
      assert.is_nil(request.header["Content-Length"])
      request.arg = { "<html>", false }
      runtime.body_filter()
      assert.is_nil(request.arg[1])
      request.arg = { "", true }
      runtime.body_filter()
      assert.equal("upstream_unreachable", cjson.decode(request.arg[1]).error.code)
      request.arg = { nil, true }
      runtime.body_filter()
      assert.is_nil(request.arg[1])
    end)

    it("show the document of an nginx error to the plugins, once", function()
      local seen_chunks = {}
      snapshot.route.plan.body_filter = { step("p", function() seen_chunks[#seen_chunks + 1] = ngx.arg[1] end) }
      local request = call("/orders")
      request.status = 504
      runtime.header_filter()
      for _, arg in ipairs({ { "<html>", false }, { "", true }, { nil, true } }) do
        request.arg = arg
        runtime.body_filter()
      end
      assert.equal(1, #seen_chunks)
      assert.equal("upstream_timeout", cjson.decode(seen_chunks[1]).error.code)
    end)

    it("name unusual errors, even before the access phase", function()
      local request = helpers.request({ status = 431, var = {} })
      runtime.header_filter()
      request.arg = { "", true }
      runtime.body_filter()
      assert.equal("error", cjson.decode(request.arg[1]).error.code)
      runtime.log()
    end)

    describe("with a plugin that observes the answer", function()
      local observed, observer

      before_each(function()
        observed = {}
        observer = {
          head = function(status, headers) observed.head = { status, headers["x-a"] } end,
          chunk = function(text, last) observed[#observed + 1] = { text, last } end,
        }
        snapshot.route.plan.access = { step("p", function() soaig.response.observe(observer) end) }
        snapshot.route.plan.body_filter = { step("q", function() ngx.arg[1] = "changed" end) }
      end)

      local function answer(change)
        local request = call("/orders", { response_headers = { ["X-A"] = "1" } })
        change(request)
        runtime.header_filter()
        for _, arg in ipairs({ { "body", false }, { nil, true } }) do
          request.arg = arg
          runtime.body_filter()
        end
        return request
      end

      it("show it before the others change it", function()
        answer(function() end)
        assert.same({ head = { 200, "1" }, { "body", false }, { "", true } }, observed)
      end)

      it("show it to each of them", function()
        local shown
        snapshot.route.plan.access[2] = step("r", function()
          soaig.response.observe({ head = function(status) shown = status end, chunk = function() end })
        end)
        observer.head = function() error("boom") end
        answer(function() end)
        assert.equal(200, shown)
      end)

      it("do not show the answer of the gateway, nor of another service", function()
        answer(function(request) request.status = 502 end)
        answer(function(request) request.ctx.soaig.failures = {} end)
        snapshot.route.plan.access[2] = step("r", function() soaig.response.error(403, "no", "No.") end)
        answer(function() end)
        assert.same({}, observed)
      end)

      it("go on when it crashes", function()
        observer.head = function() error("boom") end
        local request = answer(function() end)
        assert.same({}, observed)
        assert.equal("changed", request.arg[1])
        assert.matches("failed to observe an answer: .*boom", request.logs[1].message)
      end)
    end)

    it("leave errors of the upstream alone", function()
      for _, time in ipairs({ "0.010", "-, 0.010" }) do
        local request = call("/orders")
        request.status = 503
        request.var.upstream_header_time = time
        runtime.header_filter()
        assert.is_nil(request.ctx.soaig_error)
      end
      local request = call("/orders")
      request.status = 502
      request.var.upstream_header_time = "0.010, -"
      runtime.header_filter()
      assert.is_string(request.ctx.soaig_error)
    end)
  end)

  it("records what the service answered, not what the gateway refused", function()
    local activity = require "soaig.activity"
    snapshot.services, snapshot.consumers = { s1 = snapshot.service }, {}
    activity.flush()
    ngx.shared.soaig_activity:flush_all()
    local function log(status)
      ngx.status = status
      runtime.log()
      activity.flush()
      require("soaig.metrics").flush()
      return activity.report(snapshot).services[1]
    end
    snapshot.route.plan.access = { step("closed", function() require("soaig").response.error(503, "closed", "No.") end) }
    call("/orders")
    assert.is_nil(log(503))
    snapshot.route.plan.access = nil
    call("/orders")
    assert.equal(1, log(200).requests)
    balancer.prepare = function() return nil, "no target" end
    call("/orders")
    assert.equal(503, log(503).last_error_status)
  end)

  describe("an answer that a plugin changes", function()
    local answer, change

    before_each(function()
      answer = { status = 404, header = { ["X-A"] = "1" }, body = "service", truncated = false }
      change = function(received) received.body = received.body .. " changed" end
      snapshot.route.plan.access = { step("p", function() require("soaig").response.hold(function(received) change(received) end, 100) end) }
    end)

    --- Calls the service as nginx does, which gives `header_time` to the inner request.
    local function hold(header_time, method)
      local request = call("/orders", { method = method, var = { host = "api.com", http_host = "api.com", request_id = "id" } })
      assert.equal("@held", request.moved_to)
      request.ctx.soaig = nil
      runtime.resume_held()
      request.location = { capture = function()
        request.var.upstream_header_time = header_time
        runtime.held_header_filter()
        request.arg = { answer.body, true }
        runtime.held_body_filter()
        request.var.upstream_header_time = nil
        return answer
      end }
      request.exited = nil
      runtime.hold()
      return request
    end

    it("is sent once changed, even when it is an error of the service", function()
      local request = hold("0.010")
      assert.equal("service changed", request.body())
      assert.equal(404, request.status)
      assert.equal("1", request.header["X-A"])
      runtime.header_filter()
      assert.is_nil(request.ctx.soaig_error)
    end)

    it("leaves alone a client that asks for the inner location", function()
      helpers.context({}).ctx.soaig = nil
      assert.has_no.errors(runtime.held_header_filter)
      assert.has_no.errors(runtime.held_body_filter)
    end)

    it("becomes an error when it cannot be used", function()
      answer.status = 504
      local request = hold("-")
      assert.same({ 504, "upstream_timeout" }, { request.exited, code(request) })
      answer.status = 200
      assert.equal(502, hold("-").exited)
      answer.truncated = true
      assert.equal("response_interrupted", code(hold("0.010")))
      assert.equal("method_not_supported", code(hold("0.010", "PURGE")))
    end)
  end)

  describe("gRPC", function()
    local function grpc_call(uri, var)
      var = var or {}
      var.host, var.request_id = "api.com", "id"
      var.http_content_type = var.http_content_type or "application/grpc"
      return call(uri, { http_version = 2, method = "POST", var = var })
    end

    before_each(function()
      snapshot.service.grpc, snapshot.service.scheme = true, "grpc"
    end)

    it("sends a call to its own location, with the path of the routing", function()
      local request = grpc_call("//orders/./Get")
      assert.equal("@grpc", request.moved_to)
      assert.equal("/orders/Get", request.sent_uri)
      assert.equal("grpc", request.var.soaig_scheme)
      assert.equal("api.local:444", request.var.soaig_upstream_host)
      local ctx = request.ctx.soaig
      request.ctx.soaig = nil
      runtime.resume()
      assert.equal(ctx, request.ctx.soaig)
    end)

    it("refuses a path that the service would not receive as the plugins saw it", function()
      assert.equal("/orders/Get", grpc_call("/orders/%47et").sent_uri)
      for _, path in ipairs({ "/orders/a%2Fb", "/orders/a%20b", "/orders/{a}", "/orders/\195\169" }) do
        local request = grpc_call(path)
        assert.is_nil(request.moved_to)
        assert.equal(3, request.header["grpc-status"])
      end
    end)

    it("only goes to the services that speak it, and nothing else does", function()
      local request = call("/orders")
      assert.equal(415, request.exited)
      assert.equal("grpc_required", code(request))
      snapshot.service.grpc = false
      request = grpc_call("/orders")
      assert.is_nil(request.moved_to)
      assert.equal(12, request.header["grpc-status"])
      assert.equal("This service does not speak gRPC.", request.header["grpc-message"])
    end)

    it("gets errors that its clients understand", function()
      local request = grpc_call("/none")
      assert.equal(200, request.exited)
      assert.equal("", request.body())
      assert.equal(12, request.header["grpc-status"])
      request = grpc_call("/orders")
      request.status = 504
      runtime.header_filter()
      assert.equal(200, request.status)
      assert.equal(4, request.header["grpc-status"])
      request.arg = { "<html>", true }
      runtime.body_filter()
      assert.equal("", request.arg[1])
    end)

    it("counts by its result", function()
      local activity = require "soaig.activity"
      local seen_status
      snapshot.services, snapshot.consumers = { s1 = snapshot.service }, {}
      snapshot.route.plan.log = { step("p", function() seen_status = { soaig.response.status(), ngx.ctx.soaig.grpc_status } end) }
      activity.flush()
      ngx.shared.soaig_activity:flush_all()
      grpc_call("/orders", { upstream_trailer_grpc_status = "14" })
      runtime.log()
      assert.same({ 503, 14 }, seen_status)
      activity.flush()
      assert.equal(503, activity.report(snapshot).services[1].last_error_status)
      grpc_call("/orders")
      runtime.log()
      assert.same({ 200 }, seen_status)
      require("soaig.metrics").flush()
    end)
  end)

  it("counts odd statuses as errors", function()
    local metrics = require "soaig.metrics"
    local request = helpers.request({ status = 0 })
    runtime.log()
    metrics.flush()
    assert.equal(1, request.shared.soaig_metrics:get('soaig_node_requests_total{class="5xx"}'))
  end)
end)
