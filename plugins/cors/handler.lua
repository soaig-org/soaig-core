--- Answers preflight requests and adds CORS headers.
local soaig = require "soaig"

local _M = { name = "cors", version = "0.1.0", priority = 2000 }

function _M.prepare(config)
  local origins, any = {}, false
  for _, origin in ipairs(config.origins) do
    if origin == "*" then
      any = true
    end
    origins[origin:lower()] = true
  end
  return {
    any = any,
    origins = origins,
    methods = table.concat(config.methods, ", "),
    headers = config.headers and #config.headers > 0 and table.concat(config.headers, ", ") or nil,
    exposed_headers = config.exposed_headers and #config.exposed_headers > 0
      and table.concat(config.exposed_headers, ", ") or nil,
    credentials = config.credentials,
    max_age = config.max_age,
  }
end

local function allowed_origin(conf)
  local origin = soaig.request.header("origin")
  if not origin then
    return nil
  end
  if conf.any then
    return "*"
  end
  return conf.origins[origin:lower()] and origin or nil
end

local function add_common_headers(conf, origin)
  if not conf.any then
    soaig.response.add_header("Vary", "Origin")
  end
  if origin then
    soaig.response.set_header("Access-Control-Allow-Origin", origin)
    if conf.credentials then
      soaig.response.set_header("Access-Control-Allow-Credentials", "true")
    end
  end
end

function _M.access(conf)
  if soaig.request.method() ~= "OPTIONS" or not soaig.request.header("access-control-request-method") then
    return
  end
  soaig.state("cors").preflight = true
  local origin = allowed_origin(conf)
  add_common_headers(conf, origin)
  if not origin then
    return soaig.response.exit(204)
  end
  return soaig.response.exit(204, nil, {
    ["Access-Control-Allow-Methods"] = conf.methods,
    ["Access-Control-Allow-Headers"] = conf.headers or soaig.request.header("access-control-request-headers"),
    ["Access-Control-Max-Age"] = conf.max_age,
  })
end

function _M.header_filter(conf)
  if soaig.state("cors").preflight then
    return
  end
  local origin = allowed_origin(conf)
  add_common_headers(conf, origin)
  if origin and conf.exposed_headers then
    soaig.response.set_header("Access-Control-Expose-Headers", conf.exposed_headers)
  end
end

return _M
