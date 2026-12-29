--- Authenticates a consumer with an API key.
-- The snapshot only holds SHA-256 hashes. Keys are random 256-bit values, so a
-- fast hash is enough: there is nothing to guess.
local soaig = require "soaig"

local _M = { name = "key-auth", version = "0.2.1", priority = 1000 }

local MAX_KEY_LENGTH = 512

local function reject(message)
  return soaig.response.error(401, "unauthorized", message, { ["WWW-Authenticate"] = 'Key realm="soaig"' })
end

local function find_key(conf)
  for _, name in ipairs(conf.header_names) do
    local value = soaig.request.header(name)
    if value and value ~= "" then
      soaig.request.mark_secret(name)
      -- "Authorization: Bearer <key>" is accepted when that header is listed.
      return value:match("^[Bb]earer%s+(.+)$") or value, name
    end
  end
  for _, name in ipairs(conf.query_names or {}) do
    local value = soaig.request.query(name)
    if value and value ~= "" then
      soaig.request.mark_secret(name)
      return value, nil, name
    end
  end
end

function _M.access(conf)
  local key, header, query = find_key(conf)
  if not key then
    return reject("An API key is required.")
  end
  if #key > MAX_KEY_LENGTH then
    return reject("The API key is not valid.")
  end

  local credential = soaig.credentials.find("key-auth", soaig.crypto.sha256(key))
  if not credential or (credential.expires_at and credential.expires_at <= ngx.time()) then
    return reject("The API key is not valid.")
  end
  if not soaig.consumer.authenticate(credential.consumer, credential) then
    return reject("The API key is not valid.")
  end

  if conf.hide_credentials then
    if header then
      soaig.request.clear_header(header)
    else
      soaig.request.clear_query(query)
    end
  end
end

return _M
