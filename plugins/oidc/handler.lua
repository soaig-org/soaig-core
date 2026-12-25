--- Protects APIs and web applications with an OpenID Connect provider: checks the tokens
-- of the applications, and signs people in.
local claims_of = require "plugins.oidc.claims"
local cookies = require "plugins.oidc.cookies"
local provider = require "plugins.oidc.provider"
local sealed = require "plugins.oidc.sealed"
local sessions = require "plugins.oidc.sessions"
local soaig = require "soaig"

local _M = { name = "oidc", version = "0.1.0", priority = 1005 }

local CHALLENGE = 'Bearer realm="soaig"'
local UNREACHABLE = "The provider cannot be reached."

--- Names of the claims that the configuration uses.
local function claims_used(config)
  local names = { config.consumer_claim }
  for name in pairs(config.required_claims) do
    names[#names + 1] = name
  end
  for _, name in pairs(config.claim_headers) do
    names[#names + 1] = name
  end
  return names
end

function _M.prepare(config)
  return {
    issuer = config.issuer,
    secret = config.secret,
    client_id = config.client_id,
    -- Without audiences, a token that any application received would open this one.
    verifier = config.audiences and soaig.tokens.verifier(config),
    introspected = config.introspection and provider.introspected() or nil,
    login = config.redirect_uri and sessions.prepare(config),
    claims = claims_used(config),
    required_claims = claims_of.requirement(config.required_claims),
    claim_headers = config.claim_headers,
    consumer_claim = config.consumer_claim,
    consumer_required = config.consumer_required,
    hide_credentials = config.hide_credentials,
  }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.secret }
end

local function unavailable(message)
  return soaig.response.error(503, "unavailable", message)
end

local function reject(message, details)
  return soaig.response.error(401, "unauthorized", message, { ["WWW-Authenticate"] = CHALLENGE .. (details or "") })
end

--- Identifier and password of the gateway at the provider, with the key of the sessions.
-- They change with the file of the secret.
local function client_of(conf)
  local secret = soaig.secrets.get(conf.secret)
  if not secret then
    soaig.log.error("oidc: no secret named ", conf.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return nil
  end
  if not conf.client or conf.client.secret ~= secret then
    conf.client = { id = conf.client_id, secret = secret, key = sealed.key(secret) }
  end
  return conf.client
end

--- Lets the request go on, with what the service must know of the client.
local function accept(conf, subject, headers, proof)
  local credential = { name = "oidc", proof = proof }
  local consumer = soaig.consumer.find(subject)
  if consumer then
    soaig.consumer.authenticate(consumer.id, credential)
  elseif conf.consumer_required then
    return soaig.response.error(403, "forbidden", "This account does not belong to a known consumer.")
  else
    soaig.credentials.accept(credential)
  end
  for name in pairs(conf.claim_headers) do
    if headers[name] then
      soaig.request.set_header(name, headers[name])
    else
      -- The client must not write it in place of the gateway.
      soaig.request.clear_header(name)
    end
  end
  if conf.login then
    cookies.hide(conf.login.cookies)
  end
end

--- Claims of a token that the provider alone can read. Returns the same as
-- soaig.tokens.verify.
local function introspect(conf, settings, token)
  local claims, unknown = provider.introspect(conf.introspected, settings, conf.client, token)
  if unknown then
    return nil, "The provider cannot check the token.", 503
  end
  if not claims then
    return nil, "The token is not valid."
  end
  local refusal = soaig.tokens.refusal(conf.verifier, claims)
  if refusal then
    return nil, refusal
  end
  return claims
end

local function is_signed_token(token)
  return token:find("^[%w_-]+%.[%w_-]+%.[%w_-]+$") ~= nil
end

local function serve_application(conf, token)
  local settings = provider.settings(conf.issuer)
  if not settings then
    return unavailable(UNREACHABLE)
  end
  local claims, message, status
  if conf.introspected and not is_signed_token(token) then
    claims, message, status = introspect(conf, settings, token)
  else
    claims, message, status = soaig.tokens.verify(conf.verifier, token, settings.jwks_uri)
  end
  if status then
    return unavailable(message)
  end
  if not claims then
    return reject(message, ', error="invalid_token"')
  end
  if not claims_of.satisfy(claims, conf.required_claims) then
    return soaig.response.error(403, "forbidden", "This token does not give access to this service.")
  end
  if conf.hide_credentials then
    soaig.request.clear_header("authorization")
  end
  local subject = claims_of.text(claims, conf.consumer_claim)
  return accept(conf, subject, claims_of.headers(claims, conf.claim_headers), token)
end

--- Leads a person to the provider.
local function sign_in(conf)
  local settings = provider.settings(conf.issuer)
  if not settings or not settings.authorization_endpoint then
    return unavailable(settings and "The provider does not sign people in." or UNREACHABLE)
  end
  return sessions.start(conf.login, conf.client.key, settings)
end

local function finish_sign_in(conf)
  local settings = provider.settings(conf.issuer)
  if not settings then
    return unavailable(UNREACHABLE)
  end
  return sessions.finish(conf, conf.client.key, settings, conf.client)
end

local function serve_person(conf)
  local login, path = conf.login, soaig.request.path()
  if path == login.callback then
    return finish_sign_in(conf)
  elseif path == login.logout_path then
    return sessions.close(login, provider.settings(conf.issuer))
  end
  -- An open session does not need the provider.
  local session, cookie = sessions.find(login, conf.client.key)
  if session then
    return accept(conf, session.subject, session.headers, cookie)
  end
  if not sessions.is_page() then
    return reject("Sign in first.")
  end
  return sign_in(conf)
end

local function bearer_token(conf)
  return conf.verifier and (soaig.request.header("authorization") or ""):match("^[Bb]earer +(%S+)$")
end

function _M.access(conf)
  if conf.secret and not client_of(conf) then
    return unavailable("The gateway has no valid credentials for the provider.")
  end
  local token = bearer_token(conf)
  if token then
    return serve_application(conf, token)
  elseif conf.login then
    return serve_person(conf)
  end
  return reject("A token is required.")
end

return _M
