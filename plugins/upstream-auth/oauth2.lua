--- Access tokens of OAuth 2.0, with the grant client_credentials (RFC 6749, 4.4).
-- Each worker keeps its own in memory.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = {}

-- For the servers that do not say when a token expires.
local DEFAULT_LIFETIME = 300
-- Largest part of the lifetime of a token that is left when it is renewed.
local MAX_MARGIN = 60
-- After a failure, and before another request also tries to renew a valid token.
local RETRY_SECONDS = 5
-- A service may answer 401 for something else than the token. A client must not be
-- able to flood the server of the tokens.
local MIN_AGE = 30

local function basic(id, secret)
  return "Basic " .. ngx.encode_base64(ngx.escape_uri(id) .. ":" .. ngx.escape_uri(secret))
end

--- Prepares the request for a token. Its `id` tells two applications apart.
function _M.client(config)
  local fields = {}
  for name, value in pairs(config.parameters) do
    fields[name] = value
  end
  fields.grant_type = "client_credentials"
  if #config.scopes > 0 then
    fields.scope = table.concat(config.scopes, " ")
  end
  local in_body = config.client_authentication == "body"
  if in_body then
    fields.client_id = config.client_id
  end
  local names, parts = {}, {}
  for name in pairs(fields) do
    names[#names + 1] = name
  end
  -- The same configuration must always give the same id.
  table.sort(names)
  for i, name in ipairs(names) do
    parts[i] = ngx.escape_uri(name) .. "=" .. ngx.escape_uri(fields[name])
  end
  local form = table.concat(parts, "&")
  return {
    id = table.concat({ config.token_url, config.client_id, config.client_authentication, form }, "\0"),
    url = config.token_url,
    client_id = config.client_id,
    in_body = in_body,
    form = form,
  }
end

--- A token to obtain and to keep, for this client and this secret.
function _M.grant(client, secret)
  local form, authorization = client.form, nil
  if client.in_body then
    form = form .. "&client_secret=" .. ngx.escape_uri(secret)
  else
    authorization = basic(client.client_id, secret)
  end
  return {
    url = client.url,
    request = {
      method = "POST",
      headers = {
        ["Content-Type"] = "application/x-www-form-urlencoded",
        Accept = "application/json",
        Authorization = authorization,
      },
      body = form,
      keepalive = false,
    },
    obtained = 0, renew = 0, expires = 0,
  }
end

--- The document of a token, or nil and why there is none. Nothing else of the answer
-- is written in the logs: it could hold a secret.
local function read(response)
  local document = cjson.decode(response.body)
  document = type(document) == "table" and document or {}
  local token = document.access_token
  if response.status == 200 and type(token) == "string" and token:find("^[!-~]+$") then
    return document
  end
  local reason = type(document.error) == "string" and document.error:match("^[%w_]+$")
  return nil, "status " .. response.status .. ", " .. (reason or "no access token")
end

local function renew(grant)
  local response, err = soaig.http.request(grant.url, grant.request)
  local document
  if response then
    document, err = read(response)
  end
  local now = ngx.now()
  if not document then
    -- A token that is still valid stays in use.
    grant.renew = now + RETRY_SECONDS
    soaig.log.error("upstream-auth: no token from ", grant.url, ": ", err)
    return
  end
  local lifetime = tonumber(document.expires_in) or DEFAULT_LIFETIME
  grant.token, grant.obtained, grant.expires = document.access_token, now, now + lifetime
  grant.renew = grant.expires - math.min(MAX_MARGIN, lifetime / 10)
  grant.refused = false
end

--- A valid token, or nil. One request asks for it, the others wait, or go on with the
-- current token while it is valid.
function _M.token(grant)
  local now = ngx.now()
  if now >= grant.renew then
    if now < grant.expires then
      grant.renew = now + RETRY_SECONDS
    end
    soaig.shared.run(grant, renew, grant)
  end
  return ngx.now() < grant.expires and grant.token or nil
end

--- The service refused this token: asks for another one at the next request.
function _M.refused(grant, token)
  local now = ngx.now()
  if grant.token == token and not grant.refused and now - grant.obtained >= MIN_AGE then
    -- Only once for each token: the retries of a server that is down keep their pace.
    grant.refused, grant.renew = true, now
  end
end

return _M
