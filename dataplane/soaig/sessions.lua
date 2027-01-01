--- Sessions that stay on the server where they began, for the upstreams with `keep_sessions`.
-- A cookie names the server. It is computed from the configuration only, so that every
-- gateway finds the same server, even one that started a second ago.
local client_headers = require "soaig.client_headers"
local dns = require "soaig.dns"

local match = string.match
local sub = string.sub

local _M = {}

local KEY_LENGTH = 16

--- Short name that does not show what it stands for. The identifier of the upstream makes
-- it different for each one.
local function key_of(id, text)
  return sub(ngx.md5(id .. "|" .. text), 1, KEY_LENGTH)
end

--- Prepares an upstream. Each has its own cookie, because several may serve one host.
function _M.compile(id, targets)
  local session = { id = id, cookie = "soaig_server_" .. sub(ngx.md5(id), 1, 8), keys = {}, targets = {} }
  session.pattern = session.cookie .. "=(%x+)"
  for _, target in ipairs(targets) do
    local key = key_of(id, target.host .. ":" .. target.port)
    session.keys[target], session.targets[key] = key, target
  end
  return session
end

--- False for a target that fails its health checks, unless they all do.
local function is_usable(service, target)
  if not target.down then
    return true
  end
  for _, other in ipairs(service.targets) do
    if not other.down then
      return false
    end
  end
  return true
end

--- Address of the target where the session began, or another one when it is gone.
local function address_of(session, target, key)
  -- A gateway that has just started must not move the sessions: it waits for DNS.
  local other = dns.resolve(target.host)
  for _, address in ipairs(dns.addresses(target.host) or {}) do
    if key_of(session.id, address) == key then
      return address
    end
  end
  return other
end

--- Returns the target and the address of the session, or nil when this request begins one.
function _M.find(ctx)
  local session = ctx.service.session
  if not session then
    return nil
  end
  ctx.session = match(client_headers.get(ctx, "cookie") or "", session.pattern)
  local target = ctx.session and session.targets[sub(ctx.session, 1, KEY_LENGTH)]
  if not target or not is_usable(ctx.service, target) then
    return nil
  end
  local address = address_of(session, target, sub(ctx.session, KEY_LENGTH + 1))
  if address then
    return target, address
  end
end

--- Cookie to give to the client, or nil when it has the right one.
function _M.cookie(ctx, scheme)
  local session = ctx.service.session
  local value = session.keys[ctx.target] .. key_of(session.id, ctx.address)
  if value == ctx.session then
    return nil
  end
  return session.cookie .. "=" .. value .. "; Path=/; HttpOnly; SameSite=Lax" .. (scheme == "https" and "; Secure" or "")
end

return _M
