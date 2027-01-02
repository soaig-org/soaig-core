--- Entry points called by nginx.conf, one per phase.
local activity = require "soaig.activity"
local allocator = require "soaig.allocator"
local balancer = require "soaig.balancer"
local bans = require "soaig.bans"
local body = require "soaig.body"
local budgets = require "soaig.budgets"
local certificates = require "soaig.certificates"
local cjson = require "cjson.safe"
local config = require "soaig.config"
local costs = require "soaig.costs"
local counters = require "soaig.counters"
local dns = require "soaig.dns"
local fallback = require "soaig.fallback"
local findings = require "soaig.findings"
local grpc = require "soaig.grpc"
local health = require "soaig.health"
local held = require "soaig.held"
local live = require "soaig.live"
local load = require "soaig.load"
local metrics = require "soaig.metrics"
local mtls = require "soaig.mtls"
local plugins = require "soaig.plugins"
local redis = require "soaig.redis"
local saturation = require "soaig.saturation"
local secrets = require "soaig.secrets"
local sessions = require "soaig.sessions"
local soaig = require "soaig"
local node_status = require "soaig.status"
local uri = require "soaig.uri"

local gsub = string.gsub
local lower = string.lower
local match = string.match
local sub = string.sub
local traceback = debug.traceback

local _M = {}

local BUNDLED = {
  "acl", "correlation-id", "cors", "http-log", "ip-restriction", "jwt", "key-auth", "mock", "prometheus", "rate-limiting",
  "redirect", "request-size-limiting", "request-transformer", "response-transformer",
}

local ERRORS = {
  [400] = { "bad_request", "The request is malformed." },
  [404] = { "route_not_found", "No route matches this request." },
  [408] = { "request_timeout", "The request took too long to arrive." },
  [413] = { "request_too_large", "The request body is too large." },
  [414] = { "uri_too_long", "The request URI is too long." },
  [415] = { "grpc_required", "This service only answers gRPC calls, over HTTP/2." },
  [500] = { "internal_error", "The gateway hit an unexpected error." },
  [502] = { "upstream_unreachable", "The upstream service cannot be reached." },
  [503] = { "unavailable", "The gateway cannot serve this request now." },
  [504] = { "upstream_timeout", "The upstream service did not answer in time." },
}

--- Names in SOAIG_PLUGINS, where "bundled" stands for the plugins of the image. The
-- other results tell whether "installed" is there, for the ones that the control plane
-- installs, and "uploaded", for those that an administrator sent and nobody signed.
-- agent/app/config.go reads this list too.
function _M.allowed_plugins(value)
  local names, seen, with_installed, with_uploaded = {}, {}, false, false
  local function add(name)
    if not seen[name] then
      seen[name] = true
      names[#names + 1] = name
    end
  end
  for name in (value or "bundled,installed"):gmatch("[^,%s]+") do
    if name == "bundled" then
      for _, bundled in ipairs(BUNDLED) do
        add(bundled)
      end
    elseif name == "installed" then
      with_installed = true
    elseif name == "uploaded" then
      with_uploaded = true
    else
      add(name)
    end
  end
  return names, with_installed, with_uploaded
end

--- File where the agent puts the certificates of the control plane: those of the hosts,
-- and those that the gateway shows to services.
function _M.received_certificates()
  if os.getenv("SOAIG_CONTROL_PLANE") then
    return config.folder() .. "/certificates.json"
  end
end

function _M.init()
  plugins.load(_M.allowed_plugins(os.getenv("SOAIG_PLUGINS")))
  body.init(os.getenv("SOAIG_MAX_BODY_SIZE") or "10m", os.getenv("SOAIG_BODY_SIZE_CEILING") or "100m")
  dns.init()
  costs.init()
  redis.init(os.getenv("SOAIG_REDIS_URL"))
  config.init()
  certificates.init(os.getenv("SOAIG_CERTIFICATES_DIR"), _M.received_certificates(), os.getenv("SOAIG_TLS_CERTIFICATE"),
    os.getenv("SOAIG_HTTPS") ~= "on")
  secrets.init(os.getenv("SOAIG_SECRETS_DIR"))
  node_status.init(os.getenv("SOAIG_WORKER_CONNECTIONS"))
end

-- Each of these counts in the memory of its worker, where the request path takes no lock.
local COUNTED = { metrics, activity, budgets, costs, findings }
local FLUSH_SECONDS = 1

--- Gives what this worker counted to the dictionaries that all of them share. A failure
-- of one must not keep the counts of the others.
function _M.flush()
  for _, counted in ipairs(COUNTED) do
    local ok, err = xpcall(counted.flush, traceback)
    if not ok then
      ngx.log(ngx.ERR, "counts not shared: ", err)
    end
  end
  live.refresh()
  plugins.every_second()
end

function _M.init_worker()
  allocator.reserve()
  math.randomseed(ngx.now() * 1000 + ngx.worker.pid())
  config.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, _M.flush))
  saturation.init_worker()
  counters.init_worker()
  bans.init_worker()
  health.init_worker(config.current)
  certificates.init_worker(os.getenv("SOAIG_CERTIFICATES_DIR"), _M.received_certificates())
  secrets.init_worker(os.getenv("SOAIG_SECRETS_DIR"))
end

--- The agent, which only runs with a control plane, finds the last costs beside the snapshot.
function _M.exit_worker()
  local has_agent = os.getenv("SOAIG_CONTROL_PLANE") ~= nil
  costs.exit_worker(has_agent and config.folder() or nil)
end

--- Configuration of a step for this request: the one of its consumer, if any.
local function config_of(step, consumer)
  local by_consumer = consumer and step.by_consumer
  return by_consumer and by_consumer[consumer.id] or step.config
end

--- Runs the plugins of a phase, in order.
-- `stop_on_error` is set in the phases that decide whether a request may pass:
-- there, a plugin that crashes must block the request.
local function run(plan, phase, ctx, stop_on_error)
  local steps = plan and plan[phase]
  if not steps then
    return
  end
  for i = 1, #steps do
    local step = steps[i]
    local conf = config_of(step, ctx.consumer)
    if conf then
      local ok, err = xpcall(step.run, traceback, conf)
      if ctx.exited and stop_on_error then
        return
      end
      if not ok then
        ngx.log(ngx.ERR, "plugin ", step.name, " failed in ", phase, ": ", err)
        if stop_on_error then
          return soaig.response.error(500, ERRORS[500][1], ERRORS[500][2])
        end
      end
    end
  end
end

local function fail(status, code, message)
  local default = ERRORS[status]
  return soaig.response.error(status, code or default[1], message or default[2])
end

--- Host header that the service receives.
local function upstream_host(route, service)
  local client_host = ngx.var.http_host
  return route.preserve_host and client_host and client_host ~= "" and client_host or service.host_header
end

--- Tells nginx where to send the request, and under which names.
local function forward(ctx)
  local var, route, service = ngx.var, ctx.route, ctx.service
  var.soaig_scheme = service.scheme
  var.soaig_upstream_name = service.host
  var.soaig_upstream_host = upstream_host(route, service)
  mtls.present(ctx)
  if service.grpc then
    -- The path that the plugins have seen, not the one that the client wrote.
    ngx.req.set_uri(ctx.path)
    return grpc.proxy(ctx)
  end
  local target = uri.join(service.path, route.strip_path and sub(ctx.path, ctx.prefix_length + 1) or ctx.path)
  local args = var.args
  if args and args ~= "" then
    target = target .. "?" .. args
  end
  var.soaig_uri = target
  if ctx.held then
    return held.start(ctx)
  end
  return fallback.watch(ctx)
end

--- True when the Host header names the host that nginx read. The request line can
-- hold another one: RFC 9112 forbids it, and nginx refuses it in HTTP/2.
local function same_host(host, header)
  if not header or header == "" or header == host then
    return true
  end
  local name = match(header, "^%b[]") or match(header, "^[^:]*")
  return lower((gsub(name, "%.$", ""))) == host
end

--- Refuses a client that does not prove who it is, then what is turned off.
local function check_route(route)
  if route.client_rule then
    local status, code, message = mtls.refuse(route.client_rule)
    if status then
      return fail(status, code, message)
    end
  end
  if route.disabled then
    return fail(503, route.disabled .. "_disabled", "This " .. route.disabled .. " is turned off.")
  end
end

--- Refuses what the service cannot receive. After the plugins: only an accepted
-- client can make the gateway store a body.
local function check_content(ctx)
  local service = ctx.service
  local is_call = grpc.is_call()
  if is_call and not service.grpc then
    return fail(415, "grpc_not_supported", "This service does not speak gRPC.")
  elseif service.grpc and not is_call then
    return fail(415)
  end
  if is_call and not grpc.is_method(ctx.path) then
    return fail(400, "invalid_method", "The path of a gRPC call must name a method, without encoded characters.")
  end
  -- A call has no size: it is a stream, which the gateway never stores.
  if not is_call and not body.accepted(service) then
    return fail(413)
  end
end

--- Sends the request to its service, or to the next one while no target has an address, or
-- while the certificate to show is missing.
local function dispatch(ctx)
  repeat
    local ok, err = mtls.identify(ctx)
    if ok then
      ok, err = balancer.prepare(ctx)
    end
    if ok then
      return forward(ctx)
    end
    ngx.log(ngx.ERR, "service ", ctx.service.name, ": ", err)
  until not fallback.advance(ctx, 503)
  return fail(503, "upstream_unavailable", "The upstream service has no reachable target.")
end

--- Finds the route, runs the plugins and chooses the target.
function _M.access()
  local snapshot = config.current()
  local ctx = { snapshot = snapshot }
  ngx.ctx.soaig = ctx
  if not snapshot then
    return fail(503, "no_configuration", "The gateway has no configuration yet.")
  end

  local host = lower(ngx.var.host or "")
  if not same_host(host, ngx.var.http_host) then
    return fail(400)
  end

  ctx.path = uri.normalize(ngx.var.request_uri)
  local proof = certificates.proof(host, ctx.path)
  if proof then
    -- Before the plugins: an authority has no key, and calls from unknown addresses.
    return soaig.response.exit(200, proof, { ["Content-Type"] = "text/plain" })
  end
  run(snapshot.global_plan, "rewrite", ctx, true)
  if ctx.exited then
    return
  end

  ctx.host = host
  local route, prefix_length = snapshot.router:match(host, ctx.path, ngx.req.get_method(), soaig.request.header,
    soaig.request.scheme)
  if not route then
    return fail(404)
  end
  ctx.route, ctx.service, ctx.prefix_length = route, route.service, prefix_length
  ctx.max_body_size = body.limit(ctx.service)
  check_route(route)
  if ctx.exited then
    return
  end

  run(route.plan, "access", ctx, true)
  if ctx.exited then
    return
  end

  check_content(ctx)
  if ctx.exited then
    return
  end

  ctx.accepted = true
  return dispatch(ctx)
end

--- Goes on with the next service, after the failure of the current one.
function _M.fall_back()
  local ctx = fallback.resume()
  -- nginx copies this header from an answer 401, even when it does not show it.
  ngx.header["WWW-Authenticate"] = nil
  fallback.advance(ctx, tonumber(match(ngx.var.upstream_status or "", "(%d+)$")) or 502)
  return dispatch(ctx)
end

--- True when the answer comes from the service, whatever it says.
local function has_answered()
  local header_time = ngx.var.upstream_header_time
  return header_time ~= nil and sub(header_time, -1) ~= "-"
end

--- True when nginx produced the response itself, for instance a 502.
local function is_gateway_error(ctx)
  if ngx.status < 400 or (ctx and (ctx.exited or ctx.changed)) then
    return false
  end
  return not has_answered()
end

local UNUSABLE = {
  method = { 405, "method_not_supported", "This route changes its answers: it does not support this method." },
  stream = { 502, "response_is_stream", "The upstream service answered with a stream, which cannot be changed." },
  size = { 502, "response_too_large", "The answer of the upstream service is too large to be changed." },
  cut = { 502, "response_interrupted", "The upstream service stopped in the middle of its answer." },
}

--- Calls the service, then answers with what the plugins made of its answer.
function _M.hold()
  local ctx = ngx.ctx.soaig
  local answer, problem = held.call(ctx)
  if not answer then
    local refusal = UNUSABLE[problem]
    if refusal then
      return fail(refusal[1], refusal[2], refusal[3])
    end
    return fail(ERRORS[problem] and problem or 502)
  end
  ctx.changed = true
  return held.send(ctx, answer)
end

local function plan_of(ctx)
  return ctx.route and ctx.route.plan or ctx.snapshot and ctx.snapshot.global_plan
end

--- Shows the answer of the service to the plugins that asked for it, see
-- soaig.response.observe. One that fails sees nothing more.
local function show(ctx, part, ...)
  if not ctx.accepted or ctx.failures then
    return
  end
  for _, observer in ipairs(ctx.observers) do
    if not observer.failed then
      local ok, err = xpcall(observer[part], traceback, ...)
      if not ok then
        observer.failed = true
        ngx.log(ngx.ERR, "a plugin failed to observe an answer: ", err)
      end
    end
  end
end

--- Prepares the document that takes the place of an error page of nginx.
local function describe_error()
  local default = ERRORS[ngx.status] or { "error", "The gateway rejected this request." }
  if grpc.is_call() then
    ngx.ctx.soaig_error = ""
    return grpc.set_error(ngx.status, default[2])
  end
  ngx.header["Content-Type"] = "application/json; charset=utf-8"
  ngx.header["Content-Length"] = nil
  ngx.ctx.soaig_error = cjson.encode({ error = { code = default[1], message = default[2] } }) .. "\n"
end

--- Gives the client the name of its server. After the plugins: a cookie of the gateway must
-- not keep them from storing an answer.
local function keep_session(ctx)
  if ctx.service and ctx.service.session and not ctx.exited and (ctx.changed or has_answered()) then
    local cookie = sessions.cookie(ctx, soaig.request.scheme())
    if cookie then
      soaig.response.add_header("Set-Cookie", cookie)
    end
  end
end

function _M.header_filter()
  local ctx = ngx.ctx.soaig
  if is_gateway_error(ctx) then
    describe_error()
    if ctx then
      ctx.observers = nil
    end
  elseif ctx and ctx.observers then
    show(ctx, "head", ngx.status, ngx.resp.get_headers(0))
  end
  if ctx then
    run(plan_of(ctx), "header_filter", ctx)
    keep_session(ctx)
  end
end

--- Puts the error document in place of the page of nginx. Returns true when the
-- plugins have nothing to see in this chunk.
local function replace_error(request)
  if request.soaig_error_sent then
    return true
  end
  if not request.soaig_error then
    return false
  end
  if not ngx.arg[2] then
    ngx.arg[1] = nil
    return true
  end
  ngx.arg[1] = request.soaig_error
  request.soaig_error_sent = true
  return false
end

function _M.body_filter()
  local request = ngx.ctx
  if replace_error(request) then
    return
  end
  local ctx = request.soaig
  if ctx then
    if ctx.observers then
      show(ctx, "chunk", ngx.arg[1] or "", ngx.arg[2])
    end
    local plan = plan_of(ctx)
    if plan and plan.body_filter then
      run(plan, "body_filter", ctx)
    end
  end
end

metrics.define("soaig_node_requests_total", "counter", "Requests served by this node, by status class.")

local CLASS_LABELS = {}
for class = 1, 5 do
  CLASS_LABELS[class] = metrics.labels({ { "class", class .. "xx" } })
end

function _M.log()
  local ctx = ngx.ctx.soaig
  local status = ngx.status
  if grpc.is_call() then
    local code, equivalent = grpc.outcome()
    status = equivalent or status
    if ctx then
      ctx.grpc_status, ctx.status = code, status
    end
  end
  metrics.inc("soaig_node_requests_total", CLASS_LABELS[math.floor(status / 100)] or CLASS_LABELS[5])
  if ctx then
    fallback.forget(ctx)
    load.leave(ctx)
    -- What the gateway or a plugin refused says nothing of the service.
    if ctx.accepted then
      activity.record(ctx.service, ctx.consumer, status)
    end
    run(plan_of(ctx), "log", ctx)
  end
  live.record(ctx)
end

_M.balancer = balancer.run
_M.resume = grpc.resume
_M.resume_watched = fallback.resume
_M.resume_held = held.resume
-- Without context, a client asks for this location itself, and nginx answers 404.
_M.held_header_filter = function() return ngx.ctx.soaig and held.header_filter(ngx.ctx.soaig, has_answered()) end
_M.held_body_filter = function() return ngx.ctx.soaig and held.body_filter(ngx.ctx.soaig) end

--- Runs during the handshake with a client.
function _M.certificate()
  certificates.choose()
  mtls.ask(config.current())
end

--- Runs before nginx calls a target for soaig/health.lua.
function _M.check_target()
  local trust = health.trust_of(config.current(), ngx.var.http_x_soaig_upstream)
  if not trust then
    return ngx.exit(ngx.HTTP_SERVICE_UNAVAILABLE)
  end
  ngx.ctx.soaig = { service = { trust = trust } }
end

--- Runs during the handshake with a service, or with the target of a health check.
function _M.verify_service()
  mtls.verify_service(ngx.ctx.soaig)
end

return _M
