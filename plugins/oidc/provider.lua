--- Calls to the OpenID Connect provider.
local cjson = require "cjson.safe"
local lrucache = require "resty.lrucache"
local soaig = require "soaig"

local _M = {}

local SETTINGS_PATH = "/.well-known/openid-configuration"
-- How long the answer about a token is kept, and how soon to ask again after a failure.
local INTROSPECTION_TTL = 60
local FAILURE_TTL = 5
local INTROSPECTED_TOKENS = 1000

local ENDPOINTS = {
  "jwks_uri", "authorization_endpoint", "token_endpoint", "userinfo_endpoint", "introspection_endpoint",
  "end_session_endpoint",
}

--- An address is only good with TLS when the one of the provider has it.
local function is_as_safe(address, issuer)
  return type(address) == "string" and address:find(issuer:match("^https://") or "^https?://") == 1
end

--- Whether the provider wants the password in the form, and not in a header.
local function wants_form(document)
  local methods = document.token_endpoint_auth_methods_supported
  if type(methods) ~= "table" then
    return false
  end
  local supported = {}
  for _, method in ipairs(methods) do
    supported[method] = true
  end
  return supported.client_secret_post == true and not supported.client_secret_basic
end

local function read_settings(document)
  local issuer = document.issuer
  if type(issuer) ~= "string" or not is_as_safe(document.jwks_uri, issuer) then
    return nil, "not the settings of an OpenID Connect provider"
  end
  local settings = { issuer = issuer, secret_in_form = wants_form(document) }
  for _, name in ipairs(ENDPOINTS) do
    settings[name] = is_as_safe(document[name], issuer) and document[name] or nil
  end
  return settings
end

local documents = soaig.documents.new(read_settings)

--- Settings of the provider, or nil when they were never read.
function _M.settings(issuer)
  local settings = documents.get((issuer:gsub("/$", "")) .. SETTINGS_PATH)
  if settings and settings.issuer ~= issuer then
    soaig.log.error("oidc: the provider names itself ", settings.issuer, ", write it in issuer instead of ", issuer)
    return nil
  end
  return settings
end

--- Reads a JSON object. Nothing of another answer is written in the logs, except its code:
-- it could hold a secret.
local function read(response)
  local document = cjson.decode(response.body)
  document = type(document) == "table" and document or {}
  if response.status == 200 then
    return document
  end
  local code = type(document.error) == "string" and document.error:match("^[%w_]+$")
  return nil, "status " .. response.status .. (code and ", " .. code or "")
end

local function call(address, options)
  if not address then
    return nil, "it does not offer it"
  end
  options.headers.Accept = "application/json"
  local response, err = soaig.http.request(address, options)
  if not response then
    return nil, err
  end
  return read(response)
end

--- Sends a form with the identifier and the password of the gateway.
local function send(address, settings, client, fields)
  local headers = { ["Content-Type"] = "application/x-www-form-urlencoded" }
  if settings.secret_in_form then
    fields.client_id, fields.client_secret = client.id, client.secret
  else
    local credentials = ngx.escape_uri(client.id) .. ":" .. ngx.escape_uri(client.secret)
    headers.Authorization = "Basic " .. ngx.encode_base64(credentials)
  end
  return call(address, { method = "POST", headers = headers, body = ngx.encode_args(fields) })
end

--- Exchanges the code that the browser brought for the tokens of the person. `client` holds
-- the id and the secret of the gateway. Returns nil and a message after a failure.
function _M.exchange(settings, client, code, redirect_uri, code_verifier)
  return send(settings.token_endpoint, settings, client, {
    grant_type = "authorization_code", code = code, redirect_uri = redirect_uri, code_verifier = code_verifier,
  })
end

--- What the provider only says of a person in a separate answer.
function _M.userinfo(settings, access_token)
  return call(settings.userinfo_endpoint, { headers = { Authorization = "Bearer " .. access_token } })
end

-- introspection -------------------------------------------------------------

--- Memory for the answers about the tokens.
function _M.introspected()
  return assert(lrucache.new(INTROSPECTED_TOKENS))
end

local function introspect(entry, settings, client, token)
  local answer, err = send(settings.introspection_endpoint, settings, client, {
    token = token, token_type_hint = "access_token",
  })
  local now = ngx.now()
  if not answer then
    entry.known, entry.renew = false, now + FAILURE_TTL
    soaig.log.error("oidc: ", settings.issuer, " says nothing of a token: ", err)
    return
  end
  entry.known, entry.renew = true, now + INTROSPECTION_TTL
  entry.claims = nil
  if answer.active == true then
    -- Both are optional in the answer (RFC 7662).
    answer.exp = answer.exp or now + INTROSPECTION_TTL
    answer.iss = answer.iss or settings.issuer
    entry.claims = answer
  end
end

--- Claims of a token, from the provider. Returns nil when the token is not good, or nil and
-- true when the provider did not say.
function _M.introspect(memory, settings, client, token)
  local entry = memory:get(token)
  if not entry then
    entry = { renew = 0, known = false }
    memory:set(token, entry)
  end
  if ngx.now() >= entry.renew then
    soaig.shared.run(entry, introspect, entry, settings, client, token)
  end
  return entry.claims, not entry.known
end

return _M
