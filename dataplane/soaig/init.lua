--- Plugin SDK. This module is the only API a plugin may use.
-- Its functions follow semantic versioning: a breaking change bumps the major
-- number of `soaig.version`.
local addresses = require "soaig.addresses"
local bans = require "soaig.bans"
local balancer = require "soaig.balancer"
local budgets = require "soaig.budgets"
local cache = require "soaig.cache"
local cjson = require "cjson.safe"
local client_headers = require "soaig.client_headers"
local consumption = require "soaig.consumption"
local cost_budgets = require "soaig.cost_budgets"
local costs = require "soaig.costs"
local counters = require "soaig.counters"
local documents = require "soaig.documents"
local engines = require "soaig.engines"
local fallback = require "soaig.fallback"
local findings = require "soaig.findings"
local grpc = require "soaig.grpc"
local held = require "soaig.held"
local http = require "soaig.http"
local lrucache = require "resty.lrucache"
local memory = require "soaig.memory"
local metrics = require "soaig.metrics"
local plugins = require "soaig.plugins"
local queue = require "soaig.queue"
local receiver = require "soaig.receiver"
local random_bytes = require("resty.random").bytes
local secrets = require "soaig.secrets"
local shared = require "soaig.shared"
local resty_sha256 = require "resty.sha256"
local to_hex = require("resty.string").to_hex
local tokens = require "soaig.tokens"
local uri = require "soaig.uri"

local soaig = {
  version = "0.13.0",
  request = {},
  response = {},
  route = {},
  service = {},
  consumer = {},
  credentials = {},
  -- Texts that a gateway can lose without harm, see soaig.cache:
  --   get(key, shared), or nil
  --   set(key, text, seconds, shared)
  -- The workers share them, up to SOAIG_CACHE_SIZE: then what was not used for the longest
  -- time leaves. With `shared`, they are also in Redis for the other gateways, and `get`
  -- is only for the access phase.
  cache = { get = cache.get, set = cache.set },
  -- Counts of a plugin that the workers share, see soaig.memory: soaig.memory("my-plugin").
  memory = memory.of,
  metrics = { define = metrics.define, labels = metrics.labels, inc = metrics.inc, observe = metrics.observe },
  -- Counters in memory, see soaig.counters.
  counters = { get = counters.get, add = counters.add, enter = counters.enter, leave = counters.leave },
  log = {},
  crypto = {},
  -- IPv4 and IPv6 addresses, see soaig.addresses.
  addresses = {
    parse = addresses.parse, ranges = addresses.ranges, within = addresses.within, is_public = addresses.is_public,
    holder = addresses.holder,
  },
  -- Calls to other services, see soaig.http.
  http = { request = http.request, post = http.post },
  -- JSON documents of other servers, kept in memory, see soaig.documents.
  documents = { new = documents.new },
  -- JSON Web Tokens, see soaig.tokens.
  tokens = { verifier = tokens.verifier, verify = tokens.verify, refusal = tokens.refusal },
  -- Batches sent outside of requests, see soaig.queue.
  queue = { new = queue.new },
  -- Entries for Splunk, Datadog or any address, see soaig.receiver.
  receiver = { new = receiver.new },
  -- Work done once for several requests, see soaig.shared.
  shared = { run = shared.run },
  secrets = {},
  findings = {},
  budgets = {},
  costs = {},
  -- Clients refused for a while, see soaig.bans.
  bans = { use = bans.use, add = bans.add, claim = bans.claim, hold = bans.hold },
  llm = {},
}

local function context()
  return ngx.ctx.soaig
end

--- Table private to a plugin for the duration of the request.
function soaig.state(plugin)
  local ctx = context()
  ctx.state = ctx.state or {}
  local state = ctx.state[plugin]
  if not state then
    state = {}
    ctx.state[plugin] = state
  end
  return state
end

--- For the `prepare` of a plugin that has a program, `engine` in its folder: asks the gateway
-- to run it while a configuration uses the plugin, with a Unix socket as its argument.
-- Takes the handler, and returns the socket.
function soaig.start_engine(handler)
  return engines.want(handler.name, handler.version, plugins.folder(handler))
end

-- Reserved by ISO 3166 for private use: the plugin geoip writes it when it finds nothing.
local UNKNOWN_COUNTRY = "XX"

--- Country of the client, when a plugin found it before this one. Nobody looks for it
-- on a route that does not ask for it.
local function known_country(ctx)
  local country = ctx.annotations and ctx.annotations.country
  return country and country:match("^%u%u$")
end

-- request -------------------------------------------------------------------

function soaig.request.method()
  return ngx.req.get_method()
end

--- Request line as the client sent it: "GET /orders?page=2 HTTP/1.1".
function soaig.request.line()
  return ngx.var.request
end

--- Path and query, as the client sent them.
function soaig.request.uri()
  return ngx.var.request_uri
end

--- Normalized path, as used for routing.
function soaig.request.path()
  return context().path
end

--- Path after the one of the route: "/42" for "/orders/42" on the route "/orders".
function soaig.request.route_path()
  local ctx = context()
  local rest = ctx.path:sub(ctx.prefix_length + 1)
  return rest == "" and "/" or rest
end

-- Read everything rather than the first 100, which a client could fill up. The
-- size of the request line and headers is already bounded by nginx.
local UNLIMITED = 0

--- Value of a header. When it is repeated, the first value.
function soaig.request.header(name)
  local value = ngx.req.get_headers(UNLIMITED)[name]
  if type(value) == "table" then
    return value[1]
  end
  return value
end

--- Every header, by lowercase name. A repeated one holds the list of its values.
function soaig.request.headers()
  return ngx.req.get_headers(UNLIMITED)
end

function soaig.request.query(name)
  local value = ngx.req.get_uri_args(UNLIMITED)[name]
  if type(value) == "table" then
    value = value[1]
  end
  return type(value) == "string" and value or nil
end

--- Every query parameter. A repeated one holds the list of its values, and one
-- without a value holds true.
function soaig.request.queries()
  return ngx.req.get_uri_args(UNLIMITED)
end

--- Scheme that the client used, "http" or "https", even behind a load balancer that ends TLS.
function soaig.request.scheme()
  return ngx.var.soaig_client_scheme
end

--- Host that the client called, in lowercase and without its port.
function soaig.request.host()
  return context().host
end

--- Port that the client called.
function soaig.request.port()
  return tonumber(ngx.var.soaig_forwarded_port)
end

--- Address of the client: the one that a plugin gave to soaig.request.set_ip, else the one
-- that nginx knows, see SOAIG_TRUSTED_PROXIES.
function soaig.request.ip()
  return context().client_ip or ngx.var.remote_addr
end

--- Address that really connected to the gateway: the last proxy, when there are some.
function soaig.request.peer_ip()
  return ngx.var.realip_remote_addr
end

--- Gives the real address of the client, for the access phase, when a proxy tells it in
-- a header of its own. Check first that the request comes from this proxy. The plugins that
-- run next, the logs and the service see this address. Returns false when it is not one.
function soaig.request.set_ip(address)
  if not addresses.parse(address) then
    return false
  end
  context().client_ip = address
  ngx.var.soaig_client_ip = address
  return true
end

--- Country of the client, as two letters such as "FR", once the plugin geoip found it
-- on this route. Returns nil before that, and when it is not known: a private address,
-- for instance.
function soaig.request.country()
  local country = known_country(context())
  return country ~= UNKNOWN_COUNTRY and country or nil
end

--- Tells whether the plugins let the request go to its service, for the log phase.
function soaig.request.was_sent()
  return context().accepted == true
end

--- Changes a header of the request sent to the upstream.
function soaig.request.set_header(name, value)
  client_headers.keep(context(), name)
  ngx.req.set_header(name, value)
end

function soaig.request.clear_header(name)
  client_headers.keep(context(), name)
  ngx.req.clear_header(name)
end

--- Value that the client sent in Accept-Encoding, Authorization or Cookie, even when a
-- plugin changed it for the service. Never to be shown.
function soaig.request.client_header(name)
  return client_headers.get(context(), name)
end

--- Removes query parameters, then adds or replaces others.
function soaig.request.change_query(remove, set)
  local args = ngx.req.get_uri_args(UNLIMITED)
  for _, name in ipairs(remove) do
    args[name] = nil
  end
  for name, value in pairs(set or {}) do
    args[name] = value
  end
  ngx.req.set_uri_args(args)
end

function soaig.request.clear_query(name)
  soaig.request.change_query({ name })
end

--- Path that a client asks for to reach this path of the service.
local function client_path(ctx, path)
  return ctx.route.strip_path and ctx.path:sub(1, ctx.prefix_length) .. path or path
end

--- Sends another request to the service, in the access phase. Fields: method,
-- path (the one of the service, already encoded), query and body. Returns nil
-- when the route does not serve it, see soaig.route.serves.
function soaig.request.rewrite(request)
  if not soaig.route.serves(request.method, request.path) then
    return nil, "the route does not serve this request"
  end
  local ctx = context()
  ctx.path = client_path(ctx, request.path)
  ngx.req.read_body()
  ngx.req.set_method(ngx["HTTP_" .. request.method])
  ngx.req.set_uri_args(request.query or {})
  ngx.req.set_body_data(request.body or "")
  return true
end

--- Changes the path of the service that the request goes to, already encoded. The
-- route stays the same.
function soaig.request.set_path(path)
  local ctx = context()
  ctx.path = client_path(ctx, path)
end

--- Service of the workspace that HTTP requests can go to, or nil.
local function callable(name)
  local ctx = context()
  local service = ctx.snapshot.service_names[ctx.route.workspace][name]
  return service and not service.disabled and not service.grpc and service or nil
end

--- Sends the request to another service of the workspace than the one of the route, in
-- the access phase. Returns false when it does not exist, is turned off or speaks gRPC.
function soaig.request.set_service(name)
  local service = callable(name)
  if not service then
    return false
  end
  context().service = service
  return true
end

--- Size of the request body, in bytes. A body sent without its length is read
-- first, up to SOAIG_BODY_SIZE_CEILING. Returns nil when it cannot be known, as for
-- a gRPC call: it is a stream, which goes on after the access phase.
function soaig.request.body_size()
  if grpc.is_call() then
    return nil
  end
  local declared = tonumber(ngx.var.http_content_length)
  if declared then
    return declared
  end
  -- HTTP/2 and HTTP/3 bodies may come without any header that announces them.
  if not ngx.var.http_transfer_encoding and ngx.req.http_version() < 2 then
    return 0
  end
  -- nginx cannot read an HTTP/2 body of unknown length from here.
  if not pcall(ngx.req.read_body) then
    return nil
  end
  local body = ngx.req.get_body_data()
  if body then
    return #body
  end
  local name = ngx.req.get_body_file()
  local file = name and io.open(name, "rb")
  if not file then
    return 0
  end
  local size = file:seek("end")
  file:close()
  return size
end

--- First bytes of the body, and whether there are more. Without a limit, all of
-- it. For the access phase: it waits for the whole body, as nginx does before it
-- calls the upstream. Returns nil when there is no body, when the gateway will
-- refuse it for its size, and for a gRPC call.
function soaig.request.body(limit)
  local size = soaig.request.body_size()
  if not size or size == 0 or size > context().max_body_size then
    return nil
  end
  limit = limit or size
  ngx.req.read_body()
  local body = ngx.req.get_body_data()
  if not body then
    local name = ngx.req.get_body_file()
    local file = name and io.open(name, "rb")
    if not file then
      return nil
    end
    body = file:read(limit + 1) or ""
    file:close()
  end
  return body:sub(1, limit), #body > limit
end

--- Replaces the body sent to the upstream. Only after soaig.request.body().
function soaig.request.set_body(body)
  ngx.req.set_body_data(body)
end

--- Names the services of the workspace that replace the one of the route, in order,
-- while the current one is down, slow, overloaded or refuses the credentials. Each
-- item holds:
--   service  name of the service, which must speak HTTP
--   change   function called before the request goes there, to change it
-- For the access phase, with 4 items at most. The headers and the query start again
-- from what they are now: what later plugins add, such as credentials, is only for the
-- service of the route. Once an answer has begun, it is too late.
function soaig.request.fall_back(replacements)
  fallback.register(context(), replacements)
end

--- Services that failed before the current one, as a list of { service, status }, or nil.
function soaig.request.failures()
  return context().failures
end

--- Stops telling the upstream who the client is: no address and no consumer. For
-- the services of third parties.
function soaig.request.hide_client()
  ngx.var.soaig_hide_client = "1"
end

--- Encodes the bytes that a URI cannot hold: they may not be valid text, and
-- the logs that hold them would be refused.
local function printable(path)
  return path and (path:gsub("[\128-\255]", function(c)
    return ("%%%02X"):format(c:byte())
  end))
end

--- What a model consumed, under the names of the logs.
local function describe_call(call)
  if not call or not call.operation then
    return nil
  end
  local usage = call.usage or {}
  return {
    operation = call.operation,
    format = call.format,
    model = call.model,
    first_chunk = call.first_chunk,
    input_tokens = usage.input,
    cached_input_tokens = usage.cached_input,
    cache_write_tokens = usage.cache_write,
    output_tokens = usage.output,
  }
end

--- Adds a finding of a plugin to the summary of the request, for the plugins that
-- write logs. The name must not be one that the summary already has.
function soaig.request.annotate(name, value)
  local ctx = context()
  ctx.annotations = ctx.annotations or {}
  ctx.annotations[name] = value
end

--- Tells the plugins that write logs that a header or a query parameter of this request
-- holds a secret, because of the configuration and whatever its name.
function soaig.request.mark_secret(name)
  local ctx = context()
  ctx.secret_names = ctx.secret_names or {}
  ctx.secret_names[name:lower()] = true
end

--- Tells whether a plugin marked this header or query parameter as a secret.
function soaig.request.is_secret(name)
  local names = context().secret_names
  return names ~= nil and names[name:lower()] == true
end

--- Address of the target and how long it took. The last ones, when the request was
-- tried on several targets.
local function last_target(var)
  local address = var.upstream_addr or var.soaig_held_upstream or ""
  local duration = var.upstream_response_time or var.soaig_held_duration or ""
  return address:match("([^%s,]+)$"), tonumber(duration:match("([%d.]+)$"))
end

--- What happened to the request, for the log phase. It holds no header and no
-- query, where secrets may be.
function soaig.request.summary()
  local ctx, var = context(), ngx.var
  local route, consumer = ctx.route, ctx.consumer
  local upstream, upstream_duration = last_target(var)
  local summary = {
    -- Seconds since 1970.
    started_at = ngx.req.start_time(),
    duration = tonumber(var.request_time),
    request_id = var.request_id,
    client = soaig.request.ip(),
    method = ngx.req.get_method(),
    host = var.host,
    path = printable(ctx.path),
    status = soaig.response.status(),
    -- Result of a gRPC call, 0 when it succeeded.
    grpc_status = ctx.grpc_status,
    bytes_received = tonumber(var.request_length),
    bytes_sent = tonumber(var.bytes_sent),
    workspace = route and route.workspace,
    route = route and route.name,
    service = route and ctx.service.name,
    consumer = consumer and consumer.name,
    upstream = upstream,
    upstream_duration = upstream_duration,
    -- Services that failed before the one above answered.
    failures = ctx.failures,
    llm = describe_call(ctx.llm),
  }
  for name, value in pairs(ctx.annotations or {}) do
    summary[name] = value
  end
  return summary
end

-- response ------------------------------------------------------------------

--- Sets a header of the response, or removes it when the value is nil.
function soaig.response.set_header(name, value)
  ngx.header[name] = value
end

function soaig.response.add_header(name, value)
  local current = ngx.header[name]
  if current == nil then
    ngx.header[name] = value
  elseif type(current) == "table" then
    current[#current + 1] = value
    ngx.header[name] = current
  else
    ngx.header[name] = { current, value }
  end
end

--- Every header, by lowercase name. A repeated one holds the list of its values.
function soaig.response.headers()
  return ngx.resp.get_headers(UNLIMITED)
end

--- Part of the body that goes to the client, for the body_filter phase.
function soaig.response.chunk()
  return ngx.arg[1]
end

--- Replaces this part of the body. Remove Content-Length in header_filter first.
function soaig.response.set_chunk(text)
  ngx.arg[1] = text
end

--- True for the last part, which is often empty.
function soaig.response.last_chunk()
  return ngx.arg[2] == true
end

--- Status of the response. A gRPC call always answers 200: once it is over, in the
-- log phase, this is the status that its result stands for.
function soaig.response.status()
  return context().status or ngx.status
end

--- Changes the status, for the header_filter phase.
function soaig.response.set_status(status)
  ngx.status = status
end

--- Keeps the answer of the service, then calls `change` before the client receives
-- anything. For the access phase. `change` receives { status, headers, body }, modifies
-- it in place, and may wait. Its use has a cost: the client waits for the whole answer,
-- which stays in memory, and the route has neither streams, nor WebSocket, nor other
-- services to go to when its own fails. An answer of more than `max_size` bytes becomes
-- an error.
function soaig.response.hold(change, max_size)
  held.register(context(), change, max_size)
end

--- Ends the request with a response from the gateway.
-- `body` is sent as JSON when it is a table. A gRPC client gets an error of gRPC,
-- with the message of the document.
function soaig.response.exit(status, body, headers)
  context().exited = true
  ngx.status = status
  for name, value in pairs(headers or {}) do
    ngx.header[name] = value
  end
  if status >= 400 and grpc.is_call() then
    grpc.set_error(status, type(body) == "table" and body.error and body.error.message)
    ngx.send_headers()
    return ngx.exit(200)
  end
  if type(body) == "table" then
    ngx.header["Content-Type"] = "application/json; charset=utf-8"
    body = cjson.encode(body)
  end
  if body then
    ngx.header["Content-Length"] = #body + 1
    ngx.say(body)
  elseif status ~= 204 then
    ngx.header["Content-Length"] = 0
    -- Otherwise nginx adds its own HTML page to an error or a redirect.
    ngx.send_headers()
  end
  return ngx.exit(status)
end

--- Ends the request with these exact bytes, in place of the service. The headers may be
-- the ones of soaig.response.observe.
function soaig.response.replay(status, headers, body)
  context().exited = true
  ngx.status = status
  for name, value in pairs(headers) do
    ngx.header[name] = value
  end
  ngx.header["Content-Length"] = #body
  -- Without this, nginx writes its own page for a redirection without body.
  ngx.send_headers()
  ngx.print(body)
  return ngx.exit(status)
end

--- Shows the answer of the service as it was given, before any plugin changes it. For
-- the access phase. `observer` holds two functions:
--   head(status, headers)  called once
--   chunk(text, last)      called for each part of the body
-- Several plugins may each have their own. Neither is called when the gateway answers, or a service that replaces the one asked.
function soaig.response.observe(observer)
  local ctx = context()
  ctx.observers = ctx.observers or {}
  ctx.observers[#ctx.observers + 1] = observer
end

--- Ends the request with the standard error document.
function soaig.response.error(status, code, message, headers)
  return soaig.response.exit(status, { error = { code = code, message = message } }, headers)
end

-- entities ------------------------------------------------------------------

local function public(entity)
  return entity and { id = entity.id, name = entity.name, workspace = entity.workspace }
end

function soaig.route.get()
  return public(context().route)
end

--- Tells whether a client that sends this method and this path of the service
-- goes through the current route, with the same plugins.
function soaig.route.serves(method, path)
  local ctx = context()
  local target = client_path(ctx, path)
  if uri.normalize(target) ~= target then
    return false
  end
  local route, prefix_length = ctx.snapshot.router:match(ctx.host, target, method, soaig.request.header,
    soaig.request.scheme)
  return route == ctx.route and (not route.strip_path or prefix_length == ctx.prefix_length)
end

function soaig.service.get()
  return public(context().service)
end

--- Calls a service of the workspace, for the access phase. The request of the client stays
-- as it is. `path` comes after the one of the service, and `options` are the ones of
-- soaig.http.request. Mark the option that names the service with "x-soaig-entity" in the
-- schema of the plugin: it then always exists. Returns { status, headers, body }, or nil
-- and a message.
function soaig.service.call(name, path, options)
  local service = callable(name)
  if not service then
    return nil, "the service " .. name .. " does not exist, is turned off or speaks gRPC"
  end
  local target = balancer.next_target(service)
  if not target then
    return nil, "the service " .. name .. " has no target"
  end
  options.host, options.headers = service.host, options.headers or {}
  options.headers.Host = service.host_header
  local address = ("%s://%s:%d%s"):format(service.scheme, target.host, target.port, uri.join(service.path, path))
  return http.request(address, options)
end

--- Consumer identified by an authentication plugin, or nil.
function soaig.consumer.get()
  return context().consumer
end

function soaig.consumer.in_group(name)
  local consumer = context().consumer
  for _, group in ipairs(consumer and consumer.groups or {}) do
    if group == name then
      return true
    end
  end
  return false
end

--- Finds a consumer of the workspace by its custom_id.
function soaig.consumer.find(custom_id)
  local ctx = context()
  local consumers = ctx.snapshot.custom_ids[ctx.route.workspace]
  return consumers and custom_id ~= nil and public(consumers[custom_id]) or nil
end

--- Attaches a consumer to the request. Later plugins and the upstream see it. For
-- `credential`, see soaig.credentials.accept.
function soaig.consumer.authenticate(consumer_id, credential)
  local ctx = context()
  local consumer = ctx.snapshot.consumers[consumer_id]
  -- A consumer only exists inside its workspace.
  if not consumer or (ctx.route and consumer.workspace ~= ctx.route.workspace) then
    return nil, "unknown consumer"
  end
  ctx.consumer = consumer
  ctx.credential = credential
  ngx.var.soaig_consumer_id = consumer_id
  ngx.var.soaig_consumer_name = consumer.name
  ngx.var.soaig_consumer_groups = table.concat(consumer.groups or {}, ",")
  return consumer
end

--- Finds a credential by type and identifier, for instance the hash of a key.
function soaig.credentials.find(kind, identifier)
  local credentials = context().snapshot.credentials[kind]
  return credentials and credentials[identifier]
end

--- Tells whether a credential opens this workspace now: its consumer is there, and it has
-- not expired. The request stays without consumer.
function soaig.credentials.is_valid(kind, identifier)
  local credential = soaig.credentials.find(kind, identifier)
  if not credential or (credential.expires_at and credential.expires_at <= ngx.time()) then
    return false
  end
  local ctx = context()
  local consumer = ctx.snapshot.consumers[credential.consumer]
  return consumer ~= nil and consumer.workspace == ctx.route.workspace
end

--- Tells the later plugins that this one verified the credential of the client, when no
-- consumer has it. The upstream does not see it. `credential` holds:
--   name   name of the plugin
--   proof  what the client presented, when the consumer is not enough to tell the
--          clients apart
function soaig.credentials.accept(credential)
  context().credential = credential
end

--- Tells whether a plugin before this one verified the credential of the client, with or
-- without a consumer.
function soaig.credentials.accepted()
  local ctx = context()
  return ctx.consumer ~= nil or ctx.credential ~= nil
end

--- What the client presented to the plugin that verified it, even when the request does not
-- hold it any more, or nil. Never to be shown.
function soaig.credentials.proof()
  local credential = context().credential
  return credential and credential.proof
end

--- Value of a secret of the workspace, see soaig.secrets. Read it for each
-- request: it may change. Returns nil when the gateway does not have it.
function soaig.secrets.get(name)
  return secrets.get(context().route.workspace, name)
end

--- Tells the other plugins what this one found in the request, without showing it. `found`
-- has the fields of soaig.findings.record.
function soaig.findings.note(found)
  local ctx = context()
  ctx.findings = ctx.findings or {}
  ctx.findings[#ctx.findings + 1] = found
end

--- Shows something suspicious in the page Security of the portal, in the access phase.
-- `conf` is the configuration that the plugin received. `found` holds:
--   finding   short name, such as "attack"
--   refused   whether the client is refused
--   score     how serious it is
--   rules     what matched, as a list of { id or name, message, fields }. A finding
--             without rules is only counted. Never put there a value sent by the client.
function soaig.findings.record(conf, found)
  soaig.findings.note(found)
  local ctx = context()
  local consumer = ctx.consumer
  findings.record({
    route = ctx.route.id,
    plugin = conf._id,
    finding = found.finding,
    refused = found.refused or false,
    country = known_country(ctx),
    score = found.score,
    rules = found.rules,
    request = {
      request_id = ngx.var.request_id,
      method = ngx.req.get_method(),
      path = printable(ctx.path),
      client = soaig.request.ip(),
      consumer = consumer and consumer.name,
    },
  })
end

--- What the plugins found in this request, as they gave it to soaig.findings.record or
-- soaig.findings.note.
function soaig.findings.list()
  return context().findings or {}
end

--- Adds the request to the calls that have a price, in the log phase. The Admin API gives
-- what they cost each month, by consumer, service and route. `price` is a number, and
-- `currency` a code of three capital letters. `used_tokens` is optional, a list of:
--   provider  service that answered
--   model     name of the model, in letters, digits and "._:/@-", or "" for the others
--   kind      "input", "cached_input", "cache_write" or "output"
--   price     of a million of these tokens
--   count     how many of them
function soaig.costs.record(price, currency, used_tokens)
  local ctx = context()
  local cost = costs.record(ctx.route, ctx.consumer, price, currency, used_tokens)
  cost_budgets.settle(ctx, cost)
end

--- Holds what the request may cost in the budgets that cover it, in the access phase. In
-- the log phase, call soaig.costs.record if it counts, or else soaig.costs.release.
-- Returns nil and the seconds before the next month when a budget is spent: the plugin
-- then refuses the request.
function soaig.costs.hold(amount, currency)
  return cost_budgets.hold(context(), amount, currency)
end

--- Gives back what soaig.costs.hold took.
function soaig.costs.release()
  cost_budgets.release(context())
end

--- Shows a budget of the current consumer in the Admin API, each time that it is used.
-- `conf` is the configuration that the plugin received: its field `budgets` lists the
-- windows and their tokens. `budget` holds:
--   index      place of the budget in this list
--   counter    name of the counter that holds what is used
--   resets_at  end of the current window, in seconds since 1970
-- Requests without consumer are left out.
function soaig.budgets.track(conf, budget)
  local consumer = context().consumer
  if consumer then
    budgets.track(budget.counter, {
      plugin = conf._id,
      consumer = consumer.id,
      index = budget.index,
      window = conf.budgets[budget.index].window,
      resets_at = budget.resets_at,
      last_used_at = ngx.time(),
    })
  end
end

--- What the workspace of the route knows of the client at this address, given in bytes.
-- See soaig.bans.find. Every plugin that bans in this workspace shares the bans, but
-- only the ones that look at them refuse the client. Call soaig.bans.use in `prepare`.
function soaig.bans.find(address)
  local ctx = context()
  local client = bans.find(ctx.snapshot, ctx.route.workspace, addresses.holder(address))
  client.country = known_country(ctx)
  return client
end

-- models --------------------------------------------------------------------

--- Tells the other plugins what the request asks a model. `call` holds:
--   operation    "chat", "responses", "messages" or "embeddings", or nil when the
--                request consumes no token
--   asks_budget  true when the client only asks for the state of its token budget
--   format       format of the provider, "openai" or "anthropic"
--   model        name of the model, as the provider knows it
--   request      document sent by the client, to be read only
--   cached       true when a plugin gives again an earlier answer: nothing is consumed
--   usage        once known: input (all of it), cached_input and cache_write (parts
--                of input) and output, in tokens
--   complete     true when `usage` is final
--   events       events received so far, when the answer is a stream
--   first_chunk  seconds before the first part of a stream
function soaig.llm.start(call)
  context().llm = call
end

--- What the request asks a model, or nil when no plugin called soaig.llm.start.
function soaig.llm.call()
  return context().llm
end

--- Tokens that the current call may consume, as input, cached_input, cache_write and
-- output, without counting any of them twice. `most_output` bounds the output, which the
-- request may bound too.
function soaig.llm.estimate(most_output)
  return consumption.estimate(context().llm, most_output)
end

--- Tokens that the current call consumed, in the log phase, with the same fields, or nil
-- when it consumed none. The estimate stands for what the provider did not tell.
function soaig.llm.consumed(estimate)
  return consumption.final(context().llm, soaig.response.status(), estimate)
end

local ERROR_TYPES = {
  [400] = "invalid_request_error", [403] = "permission_error", [404] = "not_found_error",
  [413] = "request_too_large", [429] = "rate_limit_error",
}

--- Ends the request with an error that the clients of OpenAI and of Anthropic both
-- understand. They would send it again by themselves, which is of no use here.
function soaig.llm.refuse(status, code, message, headers)
  headers = headers or {}
  headers["X-Should-Retry"] = "false"
  local kind = ERROR_TYPES[status] or "api_error"
  return soaig.response.exit(status, { type = "error", error = { type = kind, code = code, message = message } }, headers)
end

-- crypto --------------------------------------------------------------------

local digests = assert(lrucache.new(4096))

--- Hexadecimal SHA-256, with a small per-worker cache.
function soaig.crypto.sha256(value)
  local digest = digests:get(value)
  if not digest then
    local sha = resty_sha256:new()
    sha:update(value)
    digest = to_hex(sha:final())
    digests:set(value, digest)
  end
  return digest
end

--- Unpredictable identifier of that many bytes, in hexadecimal.
function soaig.crypto.random_hex(bytes)
  return to_hex(random_bytes(bytes))
end

-- logs ----------------------------------------------------------------------

for name, level in pairs({ error = ngx.ERR, warn = ngx.WARN, info = ngx.INFO, debug = ngx.DEBUG }) do
  soaig.log[name] = function(...)
    ngx.log(level, ...)
  end
end

return soaig
