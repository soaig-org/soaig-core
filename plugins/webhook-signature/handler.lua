--- Checks that a webhook comes from GitHub, Stripe or Slack, before the service receives it.
-- They sign the exact bytes of the body with a secret that they share with the gateway.
local hmac = require "resty.openssl.hmac"
local soaig = require "soaig"
local to_hex = require("resty.string").to_hex

-- With the authentication, and before the plugins that may change the body.
local _M = { name = "webhook-signature", version = "0.1.0", priority = 990 }

local function header(name)
  return soaig.request.header(name) or ""
end

-- What the headers of each provider hold:
--   signatures  in hexadecimal, one of them must be right
--   time        when it was signed, in seconds since 1970, as a text
--   prefix      what is signed before the body
local READERS = {}

function READERS.github()
  return { signatures = { header("x-hub-signature-256"):match("^sha256=(%x+)$") }, prefix = "" }
end

--- "t=1766923200,v1=5257...,v1=6ffb...,v0=...": one "v1" for each secret, while the old one
-- still works. The other fields prove nothing.
function READERS.stripe()
  local signatures, time = {}, ""
  for name, value in header("stripe-signature"):gmatch("([^,=%s]+)=([^,]*)") do
    if name == "v1" then
      signatures[#signatures + 1] = value
    elseif name == "t" then
      time = value
    end
  end
  return { signatures = signatures, time = time, prefix = time .. "." }
end

function READERS.slack()
  local time = header("x-slack-request-timestamp")
  return { signatures = { header("x-slack-signature"):match("^v0=(%x+)$") }, time = time, prefix = "v0:" .. time .. ":" }
end

function _M.prepare(config)
  return { read = READERS[config.provider], secret = config.secret, max_age = config.max_age }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.secret }
end

local function reject(message)
  return soaig.response.error(401, "unauthorized", message, { ["WWW-Authenticate"] = 'Webhook realm="soaig"' })
end

--- Whether the time is close to now. A time in the future would be accepted for too long.
local function is_recent(time, max_age)
  return time:find("^%d+$") ~= nil and math.abs(ngx.now() - tonumber(time)) <= max_age
end

--- Compares two texts in a time that does not tell where they differ.
local function same(one, other)
  if #one ~= #other then
    return false
  end
  local difference = 0
  for i = 1, #one do
    difference = bit.bor(difference, bit.bxor(one:byte(i), other:byte(i)))
  end
  return difference == 0
end

local function is_signed(delivery, secret, body)
  local expected = to_hex(assert(assert(hmac.new(secret, "sha256")):final(delivery.prefix .. body)))
  for _, signature in ipairs(delivery.signatures) do
    if same(signature, expected) then
      return true
    end
  end
  return false
end

--- The whole body, or nil when it is too large.
local function read_body()
  return soaig.request.body_size() == 0 and "" or soaig.request.body()
end

function _M.access(conf)
  local delivery = conf.read()
  if #delivery.signatures == 0 then
    return reject("A signed webhook is required.")
  end
  if delivery.time and not is_recent(delivery.time, conf.max_age) then
    return reject("The signature of the webhook is too old, or has no valid time.")
  end
  local secret = soaig.secrets.get(conf.secret)
  if not secret then
    soaig.log.error("webhook-signature: no secret named ", conf.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return soaig.response.error(503, "webhook_secret_unavailable", "The gateway cannot check the signature of this webhook.")
  end
  local body = read_body()
  if not body then
    return soaig.response.error(413, "request_too_large", "The request body is too large.")
  end
  if not is_signed(delivery, secret, body) then
    return reject("The signature of the webhook is not valid.")
  end
  if not soaig.credentials.accepted() then
    soaig.credentials.accept({ name = _M.name })
  end
end

return _M
