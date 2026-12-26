--- Authenticates a consumer with a JSON Web Token.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "jwt", version = "0.3.4", priority = 1010 }

-- Where an application learns who signs people in (RFC 9728), after the address
-- of the resource: a route only receives what is under its own path.
local METADATA_PATH = "/.well-known/oauth-protected-resource"

-- resource ------------------------------------------------------------------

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
  local verifier, err = soaig.tokens.verifier({
    issuer = config.issuer,
    -- A token is only good for the resource that it was issued for.
    audiences = config.audiences or config.resource and { config.resource },
    algorithms = config.algorithms,
    leeway = config.leeway,
    public_key = config.public_key,
  })
  if not verifier then
    return nil, err
  end
  local prepared = {
    verifier = verifier,
    jwks_uri = config.jwks_uri,
    consumer_claim = config.consumer_claim,
    consumer_required = config.consumer_required,
    hide_credentials = config.hide_credentials,
    challenge = 'Bearer realm="soaig"',
  }
  if config.resource then
    describe_resource(prepared, config)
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
  local claims, message, status = soaig.tokens.verify(conf.verifier, token, conf.jwks_uri)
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
