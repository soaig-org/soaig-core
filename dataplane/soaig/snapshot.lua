--- Turns a decoded snapshot document into the tables read on the request path.
-- Building never touches the active configuration, so a rejected snapshot has
-- no effect on traffic.
local bans = require "soaig.bans"
local cost_budgets = require "soaig.cost_budgets"
local mtls = require "soaig.mtls"
local plugins = require "soaig.plugins"
local router = require "soaig.router"
local sessions = require "soaig.sessions"

local _M = {}

-- The control plane writes 1 for most documents, 2 when one asks for mutual TLS, 3 when it
-- revokes clients too, 4 when it revokes servers: a gateway that does not know it must
-- refuse the document, rather than forget to check them.
_M.FORMAT = 4
local READABLE = { true, true, true, [_M.FORMAT] = true }

local function gcd(a, b)
  while b ~= 0 do
    a, b = b, a % b
  end
  return a
end

--- Weights divided by their greatest common divisor, and their sum.
local function reduce(targets)
  local divisor = 0
  for _, target in ipairs(targets) do
    divisor = gcd(target.weight or 1, divisor)
  end
  local weights, total = {}, 0
  for i, target in ipairs(targets) do
    weights[i] = divisor > 0 and (target.weight or 1) / divisor or 0
    total = total + weights[i]
  end
  return weights, total
end

--- Smooth weighted round robin, unrolled into a fixed sequence.
function _M.sequence(targets)
  local weights, total = reduce(targets)
  local current = {}
  for i = 1, #targets do
    current[i] = 0
  end
  local sequence = {}
  for step = 1, total do
    local best
    for i = 1, #targets do
      current[i] = current[i] + weights[i]
      if weights[i] > 0 and (not best or current[i] > current[best]) then
        best = i
      end
    end
    current[best] = current[best] - total
    sequence[step] = targets[best]
  end
  return sequence
end

--- The balancer API takes seconds.
local function seconds(milliseconds)
  return milliseconds and milliseconds / 1000
end

--- Name of the connections of a service. A connection checked with some authorities is not
-- good for others, nor for the same ones after a revocation.
local function pool_of(service, tls)
  if service.authorities then
    return service.host .. "|" .. ngx.md5(service.authorities .. (service.revocations or ""))
  end
  return tls and service.host or nil
end

--- What signs a service, or the targets of an upstream. Nil for the public authorities.
local function compile_trust(kind, object, name)
  if object.authorities then
    return mtls.compile_trust(kind .. " '" .. name .. "'", object.authorities, object.revocations)
  end
end

--- Upstream of a service: its own address when it names none. Nil when it does not exist.
local function upstream_of(service, upstreams)
  if not service.upstream then
    return { targets = { { host = service.host, port = service.port, weight = 1 } } }
  end
  return upstreams[service.upstream]
end

local function compile_session(service, upstream)
  if upstream.keep_sessions then
    return sessions.compile(service.upstream, upstream.targets)
  end
end

local function compile_service(service, upstreams)
  local upstream = upstream_of(service, upstreams)
  if not upstream then
    return nil, "service '" .. service.name .. "' uses an unknown upstream"
  end
  local tls = service.protocol == "https" or service.protocol == "grpcs"
  local trust, err = compile_trust("service", service, service.name)
  if err then
    return nil, err
  end
  local default_port = tls and 443 or 80
  local host_header = service.host
  if service.port ~= default_port then
    host_header = host_header .. ":" .. service.port
  end
  return {
    id = service.id,
    name = service.name,
    workspace = service.workspace,
    disabled = service.enabled == false,
    scheme = service.protocol,
    grpc = service.protocol == "grpc" or service.protocol == "grpcs",
    tls = tls,
    host = service.host,
    host_header = host_header,
    client_certificate = service.client_certificate,
    trust = trust,
    pool = pool_of(service, tls),
    path = service.path or "/",
    connect_timeout = seconds(service.connect_timeout),
    write_timeout = seconds(service.write_timeout),
    read_timeout = seconds(service.read_timeout),
    retries = service.retries or 0,
    max_body_size = service.max_body_size,
    targets = _M.sequence(upstream.targets),
    distinct_targets = upstream.targets,
    checked = upstream.health_check ~= nil,
    session = compile_session(service, upstream),
    least_requests = upstream.balancing == "least_requests",
  }
end

local function compile_services(document)
  local services = {}
  for _, service in ipairs(document.services or {}) do
    local compiled, err = compile_service(service, document.upstreams or {})
    if not compiled then
      return nil, err
    end
    services[service.id] = compiled
  end
  return services
end

--- What is turned off on the way of a request, "route" or "service", if anything.
local function disabled_part(route, service)
  if route.enabled == false then
    return "route"
  end
  return service.disabled and "service" or nil
end

local function compile_route(route, services, prepared)
  local service = services[route.service]
  if not service then
    return nil, "route '" .. route.name .. "' uses an unknown service"
  end
  local plan, err = plugins.compile(route.plugins, prepared)
  if not plan then
    return nil, "route '" .. route.name .. "': " .. err
  end
  return {
    id = route.id,
    name = route.name,
    workspace = route.workspace,
    disabled = disabled_part(route, service),
    hosts = route.hosts,
    paths = route.paths,
    path_type = route.path_type,
    methods = route.methods,
    schemes = route.schemes,
    headers = route.headers,
    priority = route.priority,
    strip_path = route.strip_path,
    preserve_host = route.preserve_host,
    connect_timeout = seconds(route.connect_timeout) or service.connect_timeout,
    write_timeout = seconds(route.write_timeout) or service.write_timeout,
    read_timeout = seconds(route.read_timeout) or service.read_timeout,
    retries = route.retries or service.retries,
    service = service,
    plan = plan,
  }
end

--- Routes, an error, and what the clients of their hosts must show.
local function compile_routes(document, services, prepared, budgets)
  local routes = {}
  for i, route in ipairs(document.routes or {}) do
    local err
    routes[i], err = compile_route(route, services, prepared)
    if err then
      return nil, err
    end
    routes[i].cost_budgets = cost_budgets.of_route(budgets, routes[i])
  end
  local client_rules, err = mtls.compile_clients(document.client_authorities, document.client_revocations, routes)
  if err then
    return nil, err
  end
  return routes, nil, client_rules
end

--- Services by workspace, then by name.
local function index_names(services)
  local index = {}
  for _, service in pairs(services) do
    index[service.workspace] = index[service.workspace] or {}
    index[service.workspace][service.name] = service
  end
  return index
end

--- Consumers by workspace, then by custom_id.
local function index_custom_ids(consumers)
  local index = {}
  for _, consumer in pairs(consumers) do
    if consumer.custom_id then
      index[consumer.workspace] = index[consumer.workspace] or {}
      index[consumer.workspace][consumer.custom_id] = consumer
    end
  end
  return index
end

--- Names of the secrets that the plugins of the routes need, by workspace.
local function index_secrets(document, prepared)
  local index = {}
  for _, route in ipairs(document.routes or {}) do
    index[route.workspace] = index[route.workspace] or {}
    plugins.collect_secrets(route.plugins, prepared, index[route.workspace])
  end
  return index
end

--- When the bans of a client were lifted, by the key of the client.
local function index_lifted_bans(lifted)
  local index = {}
  for _, entry in ipairs(lifted or {}) do
    index[bans.key(entry.workspace, entry.address)] = entry.lifted_at
  end
  return index
end

--- Upstreams that have health checks, in a stable order. Nil and a message on error.
local function select_checked(upstreams)
  local checked = {}
  for id, upstream in pairs(upstreams) do
    if upstream.health_check then
      local err
      upstream.id = id
      upstream.trust, err = compile_trust("the targets of upstream", upstream.health_check, upstream.name)
      if err then
        return nil, err
      end
      checked[#checked + 1] = upstream
    end
  end
  table.sort(checked, function(a, b) return a.id < b.id end)
  return checked
end

--- Builds the runtime configuration. Returns nil and a message on error.
function _M.build(document)
  if type(document) ~= "table" or not READABLE[document.format] then
    return nil, "unsupported snapshot format"
  end
  local services, err = compile_services(document)
  if not services then
    return nil, err
  end
  local checked
  checked, err = select_checked(document.upstreams or {})
  if not checked then
    return nil, err
  end
  -- Plugin configurations by binding: one binding may serve many routes.
  local prepared = {}
  local budgets = cost_budgets.read(document)
  local routes, client_rules
  routes, err, client_rules = compile_routes(document, services, prepared, budgets)
  if not routes then
    return nil, err
  end
  local global_plan
  global_plan, err = plugins.compile(document.global_plugins, prepared)
  if not global_plan then
    return nil, err
  end

  local consumers = document.consumers or {}
  return {
    version = document.version,
    routes = routes,
    services = services,
    service_names = index_names(services),
    checked_upstreams = checked,
    router = router.new(routes),
    consumers = consumers,
    custom_ids = index_custom_ids(consumers),
    credentials = document.credentials or {},
    global_plan = global_plan,
    lifted_bans = index_lifted_bans(document.lifted_bans),
    plugins = prepared,
    secrets = index_secrets(document, prepared),
    cost_budgets = budgets,
    client_rules = client_rules,
  }
end

return _M
