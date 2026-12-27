--- Turns a decoded snapshot document into the tables read on the request path.
-- Building never touches the active configuration, so a rejected snapshot has
-- no effect on traffic.
local bans = require "soaig.bans"
local cost_budgets = require "soaig.cost_budgets"
local plugins = require "soaig.plugins"
local router = require "soaig.router"

local _M = {}

_M.FORMAT = 1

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

local function compile_service(service, upstreams)
  local targets, checked
  if service.upstream then
    local upstream = upstreams[service.upstream]
    if not upstream then
      return nil, "service '" .. service.name .. "' uses an unknown upstream"
    end
    targets, checked = upstream.targets, upstream.health_check ~= nil
  else
    targets = { { host = service.host, port = service.port, weight = 1 } }
  end

  local tls = service.protocol == "https" or service.protocol == "grpcs"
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
    path = service.path or "/",
    connect_timeout = seconds(service.connect_timeout),
    write_timeout = seconds(service.write_timeout),
    read_timeout = seconds(service.read_timeout),
    retries = service.retries or 0,
    max_body_size = service.max_body_size,
    targets = _M.sequence(targets),
    distinct_targets = targets,
    checked = checked,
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
  return routes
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

--- Upstreams that have health checks, in a stable order.
local function select_checked(upstreams)
  local checked = {}
  for id, upstream in pairs(upstreams) do
    if upstream.health_check then
      upstream.id = id
      checked[#checked + 1] = upstream
    end
  end
  table.sort(checked, function(a, b) return a.id < b.id end)
  return checked
end

--- Builds the runtime configuration. Returns nil and a message on error.
function _M.build(document)
  if type(document) ~= "table" or document.format ~= _M.FORMAT then
    return nil, "unsupported snapshot format"
  end
  local services, err = compile_services(document)
  if not services then
    return nil, err
  end
  -- Plugin configurations by binding: one binding may serve many routes.
  local prepared = {}
  local budgets = cost_budgets.read(document)
  local routes
  routes, err = compile_routes(document, services, prepared, budgets)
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
    checked_upstreams = select_checked(document.upstreams or {}),
    router = router.new(routes),
    consumers = consumers,
    custom_ids = index_custom_ids(consumers),
    credentials = document.credentials or {},
    global_plan = global_plan,
    lifted_bans = index_lifted_bans(document.lifted_bans),
    plugins = prepared,
    secrets = index_secrets(document, prepared),
    cost_budgets = budgets,
  }
end

return _M
