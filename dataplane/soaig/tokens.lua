--- Checks JSON Web Tokens. Only public key signatures are accepted: a gateway then holds
-- nothing that could be used to forge a token.
local cjson = require "cjson.safe"
local decode_base64url = require("ngx.base64").decode_base64url
local documents = require "soaig.documents"
local lrucache = require "resty.lrucache"
local pkey = require "resty.openssl.pkey"

local _M = {}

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

-- keys ----------------------------------------------------------------------

local function open_key(text, format)
  local key, err = pkey.new(text, { format = format })
  if not key then
    return nil, err
  end
  return { key = key, type = key:get_key_type().sn }
end

local function read_key_set(document)
  if type(document.keys) ~= "table" then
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

local key_sets = documents.new(read_key_set)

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
local function keys_of(verifier, header, algorithm, jwks_uri)
  if verifier.key then
    return find({ verifier.key }, header, algorithm)
  end
  local set = key_sets.get(jwks_uri)
  local keys = find(set, header, algorithm)
  if #keys == 0 then
    set = key_sets.renew(jwks_uri)
    keys = find(set, header, algorithm)
  end
  return keys, set == nil
end

-- tokens --------------------------------------------------------------------

local function decode(part)
  local text = decode_base64url(part)
  local value = text and cjson.decode(text)
  return type(value) == "table" and value or nil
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

local function has_audience(claim, audiences)
  for _, value in ipairs(type(claim) == "table" and claim or { claim }) do
    if audiences[value] then
      return true
    end
  end
  return false
end

--- Prepares what tokens are checked against. Options:
--   issuer      expected value of the claim iss
--   audiences   the claim aud must hold one of them, or nil to accept any
--   algorithms  names of the accepted signatures
--   leeway      seconds of clock difference to accept
--   public_key  key of the issuer in PEM format, when it has no key set
-- Returns nil and a message when the key is not valid.
function _M.verifier(options)
  local verifier = { issuer = options.issuer, leeway = options.leeway, algorithms = {} }
  for _, name in ipairs(options.algorithms) do
    verifier.algorithms[name] = ALGORITHMS[name]
  end
  if options.audiences then
    verifier.audiences = {}
    for _, audience in ipairs(options.audiences) do
      verifier.audiences[audience] = true
    end
  end
  if options.public_key then
    local err
    verifier.key, err = open_key(options.public_key, "PEM")
    if not verifier.key then
      return nil, "invalid public_key: " .. err
    end
  end
  return verifier
end

--- Checks the dates, the issuer and the audience. Returns why the claims are refused, or
-- nil when they are good.
function _M.refusal(verifier, claims)
  local now = ngx.time()
  if type(claims.exp) ~= "number" or now >= claims.exp + verifier.leeway then
    return "The token has expired."
  end
  if claims.nbf ~= nil and (type(claims.nbf) ~= "number" or now < claims.nbf - verifier.leeway) then
    return "The token is not valid yet."
  end
  if claims.iss ~= verifier.issuer then
    return "The issuer of the token is not accepted."
  end
  if verifier.audiences and not has_audience(claims.aud, verifier.audiences) then
    return "The token is meant for another audience."
  end
end

--- Checks the signature and the claims of a token, for the access phase. `jwks_uri` is the
-- address of the keys of the issuer, for a verifier without public key. Returns the
-- claims, or nil, a message and, when the token could not be checked, the status 503.
function _M.verify(verifier, token, jwks_uri)
  local parsed = parse(token)
  if not parsed then
    return nil, "The token is malformed."
  end
  local header = parsed.header
  local algorithm = verifier.algorithms[header.alg]
  -- "crit" lists extensions that must be understood, and none is.
  if not algorithm or header.crit ~= nil then
    return nil, "The signature algorithm is not accepted."
  end
  local keys, unreachable = keys_of(verifier, header, algorithm, jwks_uri)
  if unreachable then
    return nil, "The keys of the issuer cannot be read.", 503
  end
  if not is_signed(token, keys, algorithm, parsed) then
    return nil, "The signature is not valid."
  end
  local refusal = _M.refusal(verifier, parsed.claims)
  if refusal then
    return nil, refusal
  end
  return parsed.claims
end

return _M
