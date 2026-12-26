--- Signs people in at the provider, with the authorization code flow and PKCE, and keeps
-- their session in an encrypted cookie. The gateways store nothing: any of them can finish
-- what another one began.
local base64 = require "ngx.base64"
local claims_of = require "plugins.oidc.claims"
local cookies = require "plugins.oidc.cookies"
local provider = require "plugins.oidc.provider"
local resty_sha256 = require "resty.sha256"
local sealed = require "plugins.oidc.sealed"
local soaig = require "soaig"

local _M = {}

-- How long a person may stay on the page of the provider.
local SIGN_IN_SECONDS = 3600
-- Browsers drop a cookie of more than 4096 bytes, with its name and its options.
local MAX_COOKIE = 4000
-- A longer address would not fit in the one of the provider.
local MAX_RETURN = 2000

--- Writes a configuration in the same way in every worker.
local function canonical(value)
  if type(value) ~= "table" then
    return #tostring(value) .. ":" .. tostring(value)
  end
  local parts = {}
  for name, item in pairs(value) do
    parts[#parts + 1] = canonical(name) .. canonical(item)
  end
  table.sort(parts)
  return "{" .. table.concat(parts) .. "}"
end

--- Prepares the sign-in, from the options of the plugin.
function _M.prepare(config)
  local origin, callback = config.redirect_uri:match("^(https?://[^/]+)(.*)$")
  local secure = origin:find("^https:") ~= nil
  local application = canonical({ config.issuer, config.client_id, config.redirect_uri })
  -- Two applications of the same host keep their sessions apart. A browser only accepts
  -- "__Host-" from this very host.
  local name = (secure and "__Host-" or "") .. "soaig-oidc-" .. soaig.crypto.sha256(application):sub(1, 12)
  return {
    issuer = config.issuer,
    client_id = config.client_id,
    redirect_uri = config.redirect_uri,
    origin = origin,
    callback = callback,
    logout_path = config.logout_path,
    secure = secure,
    scope = table.concat({ "openid", unpack(config.scopes) }, " "),
    ttl = config.session_ttl,
    cookie = name,
    browser_cookie = name .. "-browser",
    cookies = { [name] = true, [name .. "-browser"] = true },
    -- A session holds what these options took from the claims: they change, it ends.
    purpose = "session" .. canonical({
      application, config.required_claims, config.claim_headers, config.consumer_claim, config.scopes,
    }),
    sign_in_purpose = "sign-in" .. application,
    -- The identity token is for the gateway itself, and not for the API.
    verifier = soaig.tokens.verifier({
      issuer = config.issuer, audiences = { config.client_id }, algorithms = config.algorithms, leeway = config.leeway,
    }),
  }
end

local function redirect(address, set_cookie)
  return soaig.response.exit(302, nil, {
    Location = address, ["Set-Cookie"] = set_cookie, ["Cache-Control"] = "no-store",
  })
end

local function refuse(status, code, message)
  return soaig.response.error(status, code, message, { ["Cache-Control"] = "no-store" })
end

local function with_query(address, fields)
  return address .. (address:find("?", 1, true) and "&" or "?") .. ngx.encode_args(fields)
end

local function sha256(text)
  local sha = resty_sha256:new()
  sha:update(text)
  return sha:final()
end

--- Session of the request, or nil: { subject, headers, started }. The second result is
-- the cookie.
function _M.find(login, key)
  local cookie = cookies.get(login.cookie)
  local session = sealed.open(key, login.purpose, cookie)
  if session and ngx.time() < session.started + login.ttl then
    return session, cookie
  end
end

--- Tells whether a person waits for a page, rather than a script for data: only a page can
-- lead to the provider.
function _M.is_page()
  if soaig.request.method() ~= "GET" then
    return false
  end
  local mode = soaig.request.header("sec-fetch-mode")
  if mode then
    return mode == "navigate"
  end
  return (soaig.request.header("accept") or ""):find("text/html", 1, true) ~= nil
end

local function requested_address()
  local args = ngx.var.args
  local address = soaig.request.path() .. (args and "?" .. args or "")
  return #address <= MAX_RETURN and address or soaig.request.path():sub(1, MAX_RETURN)
end

--- Sends the browser to the provider. What must be remembered meanwhile travels in `state`,
-- and only this browser can come back with it.
function _M.start(login, key, settings)
  local browser = cookies.get(login.browser_cookie) or ""
  if not browser:find("^%x+$") or #browser ~= 64 then
    browser = soaig.crypto.random_hex(32)
  end
  local code_verifier, nonce = soaig.crypto.random_hex(32), soaig.crypto.random_hex(16)
  local state = sealed.seal(key, login.sign_in_purpose, {
    browser = browser, code_verifier = code_verifier, nonce = nonce, address = requested_address(), started = ngx.time(),
  })
  return redirect(with_query(settings.authorization_endpoint, {
    response_type = "code",
    client_id = login.client_id,
    redirect_uri = login.redirect_uri,
    scope = login.scope,
    state = state,
    nonce = nonce,
    code_challenge = base64.encode_base64url(sha256(code_verifier)),
    code_challenge_method = "S256",
  }), cookies.format(login.browser_cookie, browser, SIGN_IN_SECONDS, login.secure))
end

--- What `start` remembered, when this browser really started there a short time ago.
local function started_sign_in(login, key)
  local state = sealed.open(key, login.sign_in_purpose, soaig.request.query("state"))
  local issuer = soaig.request.query("iss")
  if state and state.browser == cookies.get(login.browser_cookie)
    and ngx.time() < state.started + SIGN_IN_SECONDS
    -- Which provider answers (RFC 9207).
    and (issuer == nil or issuer == login.issuer) then
    return state
  end
end

--- Checks the identity token. Returns its claims, or nil and a message.
local function identify(login, settings, tokens, nonce)
  if type(tokens.id_token) ~= "string" then
    return nil, "no identity token"
  end
  local claims, err = soaig.tokens.verify(login.verifier, tokens.id_token, settings.jwks_uri)
  if not claims then
    return nil, err
  end
  if claims.nonce ~= nonce then
    return nil, "the identity token answers another sign-in"
  end
  if claims.azp ~= nil and claims.azp ~= login.client_id then
    return nil, "the identity token was issued to another application"
  end
  return claims
end

local function lacks_one(claims, names)
  for _, name in ipairs(names) do
    if claims_of.value(claims, name) == nil then
      return true
    end
  end
  return false
end

--- Adds what the identity token lacks, from the address userinfo of the provider.
local function complete(conf, settings, claims, tokens)
  if not lacks_one(claims, conf.claims) or type(tokens.access_token) ~= "string" then
    return
  end
  local more, err = provider.userinfo(settings, tokens.access_token)
  if not more or more.sub ~= claims.sub then
    soaig.log.warn("oidc: claims are missing, and ", settings.issuer, " does not complete them: ", err or "another person")
    return
  end
  for name, value in pairs(more) do
    if claims[name] == nil then
      claims[name] = value
    end
  end
end

--- Opens the session of a person, and leads them to the page that they asked for.
local function open(conf, key, claims, address)
  local login = conf.login
  if not claims_of.satisfy(claims, conf.required_claims) then
    return refuse(403, "forbidden", "Your account does not give access to this application.")
  end
  local value = sealed.seal(key, login.purpose, {
    subject = claims_of.text(claims, conf.consumer_claim),
    headers = claims_of.headers(claims, conf.claim_headers),
    started = ngx.time(),
  })
  local cookie = cookies.format(login.cookie, value, login.ttl, login.secure)
  if #cookie > MAX_COOKIE then
    soaig.log.error("oidc: the claims in claim_headers are too large for a session")
    return refuse(500, "session_too_large", "Your account holds too much information for a session.")
  end
  return redirect(login.origin .. address, cookie)
end

--- Receives a person who comes back from the provider.
function _M.finish(conf, key, settings, client)
  local login = conf.login
  local state = started_sign_in(login, key)
  if not state then
    return refuse(400, "sign_in_expired",
      "This sign-in did not start in this browser, or took too long. Open the page again.")
  end
  local code = soaig.request.query("code")
  if not code then
    local reason = (soaig.request.query("error") or ""):match("^[%w_]+$") or "no code"
    soaig.log.warn("oidc: ", settings.issuer, " did not sign a person in: ", reason)
    return refuse(403, "sign_in_refused", "The provider did not sign you in.")
  end
  local tokens, err = provider.exchange(settings, client, code, login.redirect_uri, state.code_verifier)
  local claims
  if tokens then
    claims, err = identify(login, settings, tokens, state.nonce)
  end
  if not claims then
    soaig.log.error("oidc: the sign-in at ", settings.issuer, " failed: ", err)
    return refuse(502, "sign_in_failed", "The sign-in failed. Open the page again.")
  end
  complete(conf, settings, claims, tokens)
  return open(conf, key, claims, state.address)
end

--- Closes the session, here then at the provider.
function _M.close(login, settings)
  local expired = cookies.format(login.cookie, "", 0, login.secure)
  local address = settings and settings.end_session_endpoint
  if address then
    return redirect(with_query(address, { client_id = login.client_id }), expired)
  end
  return soaig.response.exit(200, { message = "You are signed out." }, {
    ["Set-Cookie"] = expired, ["Cache-Control"] = "no-store",
  })
end

return _M
