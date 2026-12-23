--- Services that replace the one of the route when it fails. nginx retries inside one
-- service, with the same request. Another service has its own address, and may need
-- other headers and another body: the request goes through other locations of nginx.
local activity = require "soaig.activity"

local _M = {}

-- A failure in this location leads to runtime.fall_back(), see nginx.conf.
local WATCHED = "@watched"

-- Each replacement takes two of the 10 changes of location that nginx allows.
local MAX_REPLACEMENTS = 4

-- Contexts of the requests that may change location, which empties ngx.ctx. nginx
-- does it alone after a failure, so they stay here until the end of the request.
local watched = {}

--- Keeps the replacements for this request, see soaig.request.fall_back.
function _M.register(ctx, replacements)
  local services = ctx.snapshot.service_names[ctx.route.workspace]
  local list = {}
  for _, replacement in ipairs(replacements) do
    local service = services[replacement.service]
    -- The compiler refuses both, but another plugin may build the names itself.
    if service and not service.grpc and #list < MAX_REPLACEMENTS then
      -- The operator turned a disabled one off: it receives nothing.
      if not service.disabled then
        list[#list + 1] = { service = service, change = replacement.change }
      end
    else
      ngx.log(ngx.ERR, "service ", replacement.service, " cannot replace ", ctx.service.name)
    end
  end
  ctx.replacements, ctx.replaced = list, 0
  ctx.original = { headers = ngx.req.get_headers(0), args = ngx.var.args }
end

--- Next replacement, or nil.
local function upcoming(ctx)
  return ctx.replacements and ctx.replacements[ctx.replaced + 1]
end

--- Removes what the plugins added for the previous service, such as its credentials.
local function restore(original)
  local current = ngx.req.get_headers(0)
  for name in pairs(current) do
    if original.headers[name] == nil then
      ngx.req.clear_header(name)
    end
  end
  for name, value in pairs(original.headers) do
    if current[name] ~= value then
      ngx.req.set_header(name, value)
    end
  end
  ngx.req.set_uri_args(original.args or "")
end

--- Notes that the current service failed and takes the next one. Returns false when
-- there is none.
function _M.advance(ctx, status)
  local replacement = upcoming(ctx)
  if not replacement then
    return false
  end
  local failed = ctx.service
  ngx.log(ngx.WARN, "service ", failed.name, " failed with ", status, ", trying ", replacement.service.name)
  activity.record(failed, ctx.consumer, status)
  ctx.failures = ctx.failures or {}
  ctx.failures[#ctx.failures + 1] = { service = failed.name, status = status }

  ctx.replaced = ctx.replaced + 1
  ctx.service, ctx.attempts = replacement.service, nil
  restore(ctx.original)
  replacement.change()
  return true
end

--- Moves the request where its failure is seen. Does nothing when no service is left:
-- the client then receives the answer, whatever it is.
function _M.watch(ctx)
  if upcoming(ctx) then
    watched[ngx.var.request_id] = ctx
    return ngx.exec(WATCHED)
  end
end

--- Gives its context back to the request, in the new location.
function _M.resume()
  local ctx = watched[ngx.var.request_id]
  ngx.ctx.soaig = ctx
  return ctx
end

--- Forgets the request once it is over.
function _M.forget(ctx)
  if ctx.replacements then
    watched[ngx.var.request_id] = nil
  end
end

return _M
