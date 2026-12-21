--- Turns a decoded snapshot document into the tables read on the request path.
-- Building never touches the active configuration, so a rejected snapshot has
-- no effect on traffic.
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

--- Smooth weighted round robin, unrolled into a fixed sequence.
function _M.sequence(targets)
  local divisor, total = 0, 0
  for _, target in ipairs(targets) do
    divisor = gcd(target.weight or 1, divisor)
  end
  if divisor == 0 then
    return {}
  end
  local current, weights = {}, {}
  for i, target in ipairs(targets) do
    weights[i] = (target.weight or 1) / divisor
    current[i] = 0
    total = total + weights[i]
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

local function compile_service(service, upstreams)
  local targets
  if service.upstream then
    local upstream = upstreams[service.upstream]
    if not upstream then
      return nil, "service '" .. service.name .. "' uses an unknown upstream"
    end
    targets = upstream.targets
  else
    targets = { { host = service.host, port = service.port, weight = 1 } }
  end

  local tls = service.protocol == "https"
  local default_port = tls and 443 or 80
  local host_header = service.host
  if service.port ~= default_port then
    host_header = host_header .. ":" .. service.port
  end
  return {
    id = service.id,
    name = service.name,
    workspace = service.workspace,
    scheme = service.protocol,
    tls = tls,
    host = service.host,
    host_header = host_header,
    path = service.path or "/",
    -- The balancer API takes seconds.
    connect_timeout = service.connect_timeout / 1000,
    write_timeout = service.write_timeout / 1000,
    read_timeout = service.read_timeout / 1000,
    retries = service.retries or 0,
    targets = _M.sequence(targets),
    distinct_targets = targets,
  }
end

--- Builds the runtime configuration. Returns nil and a message on error.
function _M.build(document)
  if type(document) ~= "table" or document.format ~= _M.FORMAT then
    return nil, "unsupported snapshot format"
  end

  local services = {}
  for _, service in ipairs(document.services or {}) do
    local compiled, err = compile_service(service, document.upstreams or {})
    if not compiled then
      return nil, err
    end
    services[service.id] = compiled
  end

  local prepared = {}
  local routes = {}
  for i, route in ipairs(document.routes or {}) do
    local service = services[route.service]
    if not service then
      return nil, "route '" .. route.name .. "' uses an unknown service"
    end
    local plan, err = plugins.compile(route.plugins, prepared)
    if not plan then
      return nil, "route '" .. route.name .. "': " .. err
    end
    routes[i] = {
      id = route.id,
      name = route.name,
      workspace = route.workspace,
      hosts = route.hosts,
      paths = route.paths,
      methods = route.methods,
      headers = route.headers,
      priority = route.priority,
      strip_path = route.strip_path,
      preserve_host = route.preserve_host,
      service = service,
      plan = plan,
    }
  end

  local global_plan, err = plugins.compile(document.global_plugins, prepared)
  if not global_plan then
    return nil, err
  end

  local custom_ids = {}
  for _, consumer in pairs(document.consumers or {}) do
    if consumer.custom_id then
      custom_ids[consumer.workspace] = custom_ids[consumer.workspace] or {}
      custom_ids[consumer.workspace][consumer.custom_id] = consumer
    end
  end

  local checked_upstreams = {}
  for id, upstream in pairs(document.upstreams or {}) do
    if upstream.health_check then
      upstream.id = id
      checked_upstreams[#checked_upstreams + 1] = upstream
    end
  end
  table.sort(checked_upstreams, function(a, b) return a.id < b.id end)

  return {
    version = document.version,
    routes = routes,
    checked_upstreams = checked_upstreams,
    router = router.new(routes),
    consumers = document.consumers or {},
    custom_ids = custom_ids,
    credentials = document.credentials or {},
    global_plan = global_plan,
  }
end

return _M
