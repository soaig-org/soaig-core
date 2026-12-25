--- Authenticates a consumer with a JSON Web Token.
-- Only public key signatures are accepted: a gateway then holds nothing that
-- could be used to forge a token.
local cjson = require "cjson.safe"
local decode_base64url = require("ngx.base64").decode_base64url
local lrucache = require "resty.lrucache"
local pkey = require "resty.openssl.pkey"
local soaig = require "soaig"

local _M = { name = "jwt", version = "0.3.3", priority = 1010 }

local KEYS_TTL = 600
-- An unknown key identifier may be a new key, or an attempt to flood the issuer.
local MIN_REFRESH_SECONDS = 30
local FAILURE_TTL = 5
local TIMEOUT_MS = 5000
-- Where an application learns who signs people in (RFC 9728), after the address
-- of the resource: a route only receives what is under its own path.
local METADATA_PATH = "/.well-known/oauth-protected-resource"

local RSA, EC, ED25519 = "rsaEncryption", "id-ecPublicKey", "ED25519"
local ALGORITHMS = {
  RS256 = { type = RSA, digest = "sha256" },
  RS384 = { type = RSA, digest = "sha384" },
  RS512 = { type = RSA, digest = "sha512" },
  PS256 = { type = RSA, digest = "sha256", padding = pkey.PADDINGS.RSA_PKCS1_PSS_PADDING },
  ES256 = { type = EC, digest = "sha256", size = 64, options = { ecdsa_use_raw = true } },
  ES384 = { type = EC, digest = "sha384", size = 96, options = { ecdsa_use_raw = true } },
  EdDSA = { type = ED25519 },
}

local function open_key(text, format)
  local key, err = pkey.new(text, { format = format })
  if not key then
    return nil, err
  end
  return { key = key, type = key:get_key_type().sn }
end

-- key sets ------------------------------------------------------------------

-- By address: { keys, expires, fetched }.
local key_sets = {}

local function parse_key_set(body)
  local document = cjson.decode(body)
  if type(document) ~= "table" or type(document.keys) ~= "table" then
    return nil, "not a JSON Web Key Set"
  end
  local keys = {}
  for _, jwk in ipairs(document.keys) do
    -- Sets may hold encryption keys, or types that this version does not know.
    if type(jwk) == "table" and jwk.kty ~= "oct" and (jwk.use == nil or jwk.use == "sig") then
      local key = open_key(cjson.encode(jwk), "JWK")
      if key then
        key.id, key.algorithm = jwk.kid, jwk.alg
        keys[#keys + 1] = key
      end
    end
  end
  return keys
end

local function fetch(set, uri)
  local response, err = soaig.http.request(uri, { timeout = TIMEOUT_MS })
  local keys
  if response and response.status == 200 then
    keys, err = parse_key_set(response.body)
  elseif response then
    err = "status " .. response.status
  end
  local now = ngx.now()
  set.fetched = now
  if keys then
    set.keys, set.expires = keys, now + KEYS_TTL
  else
    -- Known keys stay in use while the issuer cannot be reached.
    set.expires = now + FAILURE_TTL
    soaig.log.error("jwt: cannot read ", uri, ": ", err)
  end
end

--- Reads the key set again. Concurrent requests wait for the same answer.
local function refresh(set, uri)
  soaig.shared.run(set, fetch, set, uri)
end

--- The same, while the requests go on with the known keys: an issuer that does not answer
-- must not hold them. Not after a long time without a request: the issuer may have taken
-- a key away.
local function refresh_later(set, uri)
  if ngx.now() >= set.expires + KEYS_TTL then
    return refresh(set, uri)
  end
  set.expires = ngx.now() + FAILURE_TTL + TIMEOUT_MS / 1000
  local ok, err = ngx.timer.at(0, function(premature)
    if not premature then
      refresh(set, uri)
    end
  end)
  if not ok then
    soaig.log.error("jwt: cannot read ", uri, ": ", err)
  end
end

local function key_set(uri)
  local set = key_sets[uri]
  if not set then
    set = { expires = 0, fetched = 0 }
    key_sets[uri] = set
  end
  if ngx.now() >= set.expires then
    local renew = set.keys and refresh_later or refresh
    renew(set, uri)
  end
  return set
end

--- The keys that may have signed a token: several when nothing names the right one.
local function find(keys, header, algorithm)
  local found = {}
  for _, key in ipairs(keys or {}) do
    if key.type == algorithm.type
      and (header.kid == nil or key.id == nil or key.id == header.kid)
      and (key.algorithm == nil or key.algorithm == header.alg) then
      found[#found + 1] = key
    end
  end
  return found
end

--- Returns the possible keys of a token, and whether the issuer is unreachable.
local function keys_of(conf, header, algorithm)
  if conf.key then
    return find({ conf.key }, header, algorithm)
  end
  local set = key_set(conf.jwks_uri)
  local keys = find(set.keys, header, algorithm)
  if #keys == 0 and ngx.now() - set.fetched >= MIN_REFRESH_SECONDS then
    refresh(set, conf.jwks_uri)
    keys = find(set.keys, header, algorithm)
  end
  return keys, set.keys == nil
end

-- tokens --------------------------------------------------------------------

local function decode(part)
  local text = decode_base64url(part)
  local value = text and cjson.decode(text)
  return type(value) == "table" and value or nil
end

local function has_audience(claim, audiences)
  for _, value in ipairs(type(claim) == "table" and claim or { claim }) do
    if audiences[value] then
      return true
    end
  end
  return false
end

--- Returns why the claims are refused, or nil.
local function check_claims(conf, claims)
  local now = ngx.time()
  if type(claims.exp) ~= "number" or now >= claims.exp + conf.leeway then
    return "The token has expired."
  end
  if claims.nbf ~= nil and (type(claims.nbf) ~= "number" or now < claims.nbf - conf.leeway) then
    return "The token is not valid yet."
  end
  if claims.iss ~= conf.issuer then
    return "The issuer of the token is not accepted."
  end
  if conf.audiences and not has_audience(claims.aud, conf.audiences) then
    return "The token is meant for another audience."
  end
end

--- Splits a token into its header, its claims, its signature and the text that
-- was signed. Returns nil when it is malformed.
local function parse(token)
  local signed, encoded_signature = token:match("^([%w_-]+%.[%w_-]+)%.([%w_-]+)$")
  if not signed then
    return nil
  end
  local encoded_header, encoded_claims = signed:match("^(.*)%.(.*)$")
  local header, claims = decode(encoded_header), decode(encoded_claims)
  local signature = decode_base64url(encoded_signature)
  if header and claims and signature then
    return { header = header, claims = claims, signature = signature, signed = signed }
  end
end

-- By token, the key that signed it. A client sends the same token many times, and a
-- signature costs more than the rest of the work on a request. The claims are checked
-- each time. A key set that is read again has new keys: nothing outlives it.
local signers = assert(lrucache.new(1000))

local function is_signed_by(key, algorithm, parsed)
  if algorithm.size and #parsed.signature ~= algorithm.size then
    return false
  end
  return key.key:verify(parsed.signature, parsed.signed, algorithm.digest, algorithm.padding, algorithm.options)
end

local function is_signed(token, keys, algorithm, parsed)
  local signer = signers:get(token)
  for _, key in ipairs(keys) do
    if key == signer then
      return true
    end
  end
  for _, key in ipairs(keys) do
    if is_signed_by(key, algorithm, parsed) then
      signers:set(token, key)
      return true
    end
  end
  return false
end

--- Returns the claims of a token, or nil, a message and a status.
local function verify(conf, token)
  local parsed = parse(token)
  if not parsed then
    return nil, "The token is malformed."
  end
  local header = parsed.header
  local algorithm = conf.algorithms[header.alg]
  -- "crit" lists extensions that must be understood, and none is.
  if not algorithm or header.crit ~= nil then
    return nil, "The signature algorithm is not accepted."
  end
  local keys, unreachable = keys_of(conf, header, algorithm)
  if unreachable then
    return nil, "The keys of the issuer cannot be read.", 503
  end
  if not is_signed(token, keys, algorithm, parsed) then
    return nil, "The signature is not valid."
  end
  local refusal = check_claims(conf, parsed.claims)
  if refusal then
    return nil, refusal
  end
  return parsed.claims
end

-- resource ------------------------------------------------------------------

local function set_of(values)
  local set = {}
  for _, value in ipairs(values) do
    set[value] = true
  end
  return set
end

--- Prepares what tells an application how to obtain a token.
local function describe_resource(prepared, config)
  local base = config.resource:gsub("/$", "")
  prepared.metadata_path = base:match("^https?://[^/]+(.*)$") .. METADATA_PATH
  prepared.metadata = cjson.encode({
    resource = config.resource,
    authorization_servers = { config.issuer },
    scopes_supported = config.scopes,
    bearer_methods_supported = { "header" },
  })
  prepared.challenge = prepared.challenge .. ', resource_metadata="' .. base .. METADATA_PATH .. '"'
  if config.scopes then
    prepared.challenge = prepared.challenge .. ', scope="' .. table.concat(config.scopes, " ") .. '"'
  end
end

-- phases --------------------------------------------------------------------

function _M.prepare(config)
  -- A token is only good for the resource that it was issued for.
  local audiences = config.audiences or config.resource and { config.resource }
  local prepared = {
    issuer = config.issuer,
    jwks_uri = config.jwks_uri,
    algorithms = {},
    consumer_claim = config.consumer_claim,
    consumer_required = config.consumer_required,
    leeway = config.leeway,
    hide_credentials = config.hide_credentials,
    audiences = audiences and set_of(audiences),
    challenge = 'Bearer realm="soaig"',
  }
  if config.resource then
    describe_resource(prepared, config)
  end
  for _, name in ipairs(config.algorithms) do
    prepared.algorithms[name] = ALGORITHMS[name]
  end
  if config.public_key then
    local key, err = open_key(config.public_key, "PEM")
    if not key then
      return nil, "invalid public_key: " .. err
    end
    prepared.key = key
  end
  return prepared
end

local function reject(conf, message, details)
  return soaig.response.error(401, "unauthorized", message, { ["WWW-Authenticate"] = conf.challenge .. (details or "") })
end

function _M.access(conf)
  if conf.metadata and soaig.request.path() == conf.metadata_path then
    return soaig.response.exit(200, conf.metadata, { ["Content-Type"] = "application/json" })
  end
  local token = (soaig.request.header("authorization") or ""):match("^[Bb]earer +(%S+)$")
  if not token then
    return reject(conf, "A token is required.")
  end
  local claims, message, status = verify(conf, token)
  if status then
    return soaig.response.error(status, "unavailable", message)
  end
  if not claims then
    return reject(conf, message, ', error="invalid_token"')
  end

  local credential = { name = "jwt", proof = token }
  local consumer = soaig.consumer.find(claims[conf.consumer_claim])
  if consumer then
    soaig.consumer.authenticate(consumer.id, credential)
  elseif conf.consumer_required then
    return soaig.response.error(403, "forbidden", "This token does not belong to a known consumer.")
  else
    soaig.credentials.accept(credential)
  end
  if conf.hide_credentials then
    soaig.request.clear_header("authorization")
  end
end

return _M
