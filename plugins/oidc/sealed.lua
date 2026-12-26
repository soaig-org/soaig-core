--- Texts that only the gateways can read and write, for what the browser keeps.
local base64 = require "ngx.base64"
local cipher = require "resty.openssl.cipher"
local cjson = require "cjson.safe"
local hmac = require "resty.openssl.hmac"
local random = require "resty.openssl.rand"

local _M = {}

local CIPHER = "aes-256-gcm"
local IV_SIZE, TAG_SIZE = 12, 16

--- Key of the texts, from a secret that every gateway has.
function _M.key(secret)
  return assert(hmac.new(secret, "sha256")):final("soaig oidc 1")
end

--- Encrypts a value. It can only be opened for the same purpose.
function _M.seal(key, purpose, value)
  local iv = random.bytes(IV_SIZE)
  local machine = assert(cipher.new(CIPHER))
  local text = assert(machine:encrypt(key, iv, cjson.encode(value), false, purpose))
  return base64.encode_base64url(iv .. machine:get_aead_tag(TAG_SIZE) .. text)
end

--- Returns the value, or nil when the gateways did not write it for this purpose.
function _M.open(key, purpose, sealed)
  local bytes = sealed and base64.decode_base64url(sealed)
  if not bytes or #bytes <= IV_SIZE + TAG_SIZE then
    return nil
  end
  local iv, tag = bytes:sub(1, IV_SIZE), bytes:sub(IV_SIZE + 1, IV_SIZE + TAG_SIZE)
  local machine = assert(cipher.new(CIPHER))
  local text = machine:decrypt(key, iv, bytes:sub(IV_SIZE + TAG_SIZE + 1), false, purpose, tag)
  return text and cjson.decode(text)
end

return _M
