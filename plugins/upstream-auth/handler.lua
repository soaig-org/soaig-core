--- Calls a service with an account of the gateway: an API token, a name and a
-- password, or an access token of OAuth 2.0. Clients never see any of them.
local lrucache = require "resty.lrucache"
local oauth2 = require "plugins.upstream-auth.oauth2"
local soaig = require "soaig"

-- After the plugins that may refuse the request or change its headers. Also after
-- llm-proxy, for the providers of models that want OAuth.
local _M = { name = "upstream-auth", version = "0.1.2", priority = 740 }

-- Grants by application and secret: they outlive a change of the configuration.
local grants = assert(lrucache.new(1000))

--- What comes before the token in the header.
local function prefix_of(config)
  local scheme = config.scheme or config.header_name:lower() == "authorization" and "Bearer" or "none"
  return scheme == "none" and "" or scheme .. " "
end

function _M.prepare(config)
  return {
    secret = config.secret,
    header_name = config.header_name,
    query_name = config.query_name,
    prefix = config.username and "Basic " or prefix_of(config),
    username = config.username,
    client = config.oauth2 and oauth2.client(config.oauth2),
    hide_client = config.hide_client,
  }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.secret }
end

--- The grant of this application. It changes with the secret.
local function grant_of(conf, secret)
  if conf.granted_with ~= secret then
    local key = conf.client.id .. "\0" .. secret
    local grant = grants:get(key)
    if not grant then
      grant = oauth2.grant(conf.client, secret)
      grants:set(key, grant)
    end
    conf.grant, conf.granted_with = grant, secret
  end
  return conf.grant
end

--- What the service expects, or nil when the gateway does not have it.
local function credentials(conf, state)
  local secret = soaig.secrets.get(conf.secret)
  if not secret then
    soaig.log.error("upstream-auth: no secret named ", conf.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return nil
  end
  if conf.username then
    return ngx.encode_base64(conf.username .. ":" .. secret)
  end
  if not conf.client then
    return secret
  end
  state.grant = grant_of(conf, secret)
  state.token = oauth2.token(state.grant)
  return state.token
end

local function present(conf, value)
  -- What identifies the client at the gateway is not for the service.
  soaig.request.clear_header("Authorization")
  soaig.request.clear_header("Cookie")
  soaig.request.mark_secret(conf.query_name or conf.header_name)
  if conf.query_name then
    soaig.request.change_query({}, { [conf.query_name] = value })
  else
    soaig.request.set_header(conf.header_name, conf.prefix .. value)
  end
  if conf.hide_client then
    soaig.request.hide_client()
  end
end

function _M.access(conf)
  local state = soaig.state(_M.name)
  local value = credentials(conf, state)
  if not value then
    return soaig.response.error(503, "service_credentials_unavailable",
      "The gateway has no valid credentials for this service.")
  end
  present(conf, value)
  state.presented = true
end

function _M.header_filter()
  if soaig.state(_M.name).presented then
    -- A session opened with the account of the gateway would work without the gateway.
    soaig.response.set_header("Set-Cookie", nil)
  end
end

--- A service may revoke a token before its end.
function _M.log()
  local state = soaig.state(_M.name)
  if state.token and soaig.response.status() == 401 then
    oauth2.refused(state.grant, state.token)
  end
end

return _M
