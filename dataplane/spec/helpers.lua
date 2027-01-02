--- Stands in for the parts of the nginx API that need a request.
local cjson = require "cjson.safe"
local encode = require("ngx.base64").encode_base64url
local pkey = require "resty.openssl.pkey"
local x509 = require "resty.openssl.x509"
local crl = require "resty.openssl.x509.crl"
local revoked = require "resty.openssl.x509.revoked"
local altname = require "resty.openssl.x509.altname"
local x509_name = require "resty.openssl.x509.name"

local real = ngx

local _M = {}

local function first(headers, name)
  name = name:lower()
  for key, value in pairs(headers) do
    if key:lower() == name then
      return value, key
    end
  end
end

local function lowercase(headers)
  local result = {}
  for name, value in pairs(headers) do
    result[name:lower()] = value
  end
  return result
end

--- Stands in for ngx.req.
local function fake_req(options, headers)
  local args = options.args or {}
  return {
    get_method = function() return options.method or "GET" end,
    set_method = function(value) options.method = value end,
    get_headers = function()
      local copy = lowercase(headers)
      return setmetatable(copy, { __index = function(_, name) return rawget(copy, name:lower()) end })
    end,
    set_header = function(name, value) headers[select(2, first(headers, name)) or name] = value end,
    clear_header = function(name)
      local _, key = first(headers, name)
      if key then
        headers[key] = nil
      end
    end,
    get_uri_args = function() return args end,
    set_uri_args = function(value) args = value end,
    start_time = function() return options.start_time or 0 end,
    http_version = function() return options.http_version or 1.1 end,
    read_body = options.read_body or function() end,
    get_body_data = function() return options.body end,
    get_body_file = function() return options.body_file end,
    set_body_data = function(value) options.body = value end,
    set_uri = function(value) options.sent_uri = value end,
  }
end

--- Stands in for ngx.timer. It keeps the last callback, for the test to call.
local function fake_timer(available)
  local timer = {}
  function timer.at(_, callback, ...)
    timer.callback, timer.arguments = callback, { ... }
    return available
  end
  function timer.every(_, callback)
    timer.callback = callback
    return true
  end
  return timer
end

--- Installs a fake request and returns what the code did with it.
function _M.request(options)
  options = options or {}
  local headers = options.headers or {}
  local fake = {
    var = options.var or {},
    ctx = {},
    header = {},
    status = options.status or 200,
    arg = {},
    output = {},
    logs = {},
    now = options.now or real.now,
    req = fake_req(options, headers),
    resp = { get_headers = function() return lowercase(options.response_headers or {}) end },
    timer = fake_timer(not options.no_timer),
    sleep = options.sleep or function() end,
    request_headers = headers,
  }
  fake.var.remote_addr = fake.var.remote_addr or "192.0.2.1"
  fake.var.request_uri = options.uri or "/"
  fake.say = function(text) fake.output[#fake.output + 1] = text .. "\n" end
  fake.print = function(text) fake.output[#fake.output + 1] = text end
  fake.send_headers = function() fake.headers_sent = true end
  fake.body = function() return table.concat(fake.output) end
  fake.log = function(level, ...)
    fake.logs[#fake.logs + 1] = { level = level, message = table.concat({ ... }) }
  end
  fake.exit = function(status)
    fake.exited = status
    return status
  end
  fake.exec = function(location) fake.moved_to, fake.sent_uri = location, options.sent_uri end
  _G.ngx = setmetatable(fake, { __index = real })
  return fake
end

local function index_consumers(list)
  local consumers, custom_ids = {}, {}
  for _, consumer in ipairs(list) do
    consumers[consumer.id] = consumer
    if consumer.custom_id then
      custom_ids[consumer.custom_id] = consumer
    end
  end
  return consumers, custom_ids
end

--- A request with the context that the access phase prepares.
function _M.context(options)
  options = options or {}
  local request = _M.request(options)
  local consumers, custom_ids = index_consumers(options.consumers or {})
  request.ctx.soaig = {
    path = options.path or "/",
    prefix_length = options.prefix_length or 0,
    route = { id = "r1", name = "orders", workspace = "default", strip_path = options.strip_path },
    service = { id = "s1", name = "orders", workspace = "default" },
    snapshot = {
      consumers = consumers,
      custom_ids = { default = custom_ids },
      credentials = options.credentials or {},
      service_names = { default = options.services or {} },
      lifted_bans = options.lifted_bans or {},
    },
    consumer = options.consumer,
    max_body_size = options.max_body_size or 1000,
  }
  return request
end

--- Loads a fresh copy of a module, without its previous state.
function _M.fresh(name)
  package.loaded[name] = nil
  return require(name)
end

--- Public part of a key, as an issuer publishes it.
function _M.jwk(key, extra)
  local document = cjson.decode(key:tostring("public", "JWK"))
  for name, value in pairs(extra) do
    document[name] = value
  end
  return document
end

--- A JSON Web Token signed with this key.
function _M.sign(key, header, claims)
  local signed = encode(cjson.encode(header)) .. "." .. encode(cjson.encode(claims))
  local signature
  if header.alg:sub(1, 2) == "ES" then
    signature = key:sign(signed, "sha256", nil, { ecdsa_use_raw = true })
  elseif header.alg == "PS256" then
    signature = key:sign(signed, "sha256", pkey.PADDINGS.RSA_PKCS1_PSS_PADDING)
  elseif header.alg == "EdDSA" then
    signature = key:sign(signed)
  else
    signature = key:sign(signed, "sha256")
  end
  return signed .. "." .. encode(signature)
end

--- A certificate that signs itself, or that `issuer` signs, and its key.
function _M.certificate(names, issuer)
  local key = pkey.new({ type = "EC", curve = "prime256v1" })
  local cert, alt = x509.new(), altname.new()
  local subject = x509_name.new():add("CN", names[1] or "nobody")
  cert:set_pubkey(key)
  cert:set_version(3)
  cert:set_not_before(real.time() - 60)
  cert:set_not_after(real.time() + 3600)
  cert:set_subject_name(subject)
  cert:set_issuer_name(issuer and issuer.certificate:get_subject_name() or subject)
  for _, name in ipairs(names) do
    alt:add("DNS", name)
  end
  cert:set_subject_alt_name(alt)
  cert:set_basic_constraints({ ca = true })
  cert:sign(issuer and issuer.key or key)
  return cert:to_PEM(), key:to_PEM("private"), { certificate = cert, key = key }
end

--- The list of an authority, with the certificates that it revokes.
function _M.revoke(authority, ...)
  local list = crl.new()
  list:set_issuer_name(authority.certificate:get_subject_name())
  list:set_version(2)
  list:set_last_update(ngx.time() - 60)
  list:set_next_update(ngx.time() - 1) -- a late list still counts
  for _, identity in ipairs({ ... }) do
    assert(list:add_revoked(assert(revoked.new(identity.certificate:get_serial_number(), ngx.time() - 60, 0))))
  end
  assert(list:sign(authority.key))
  return list:to_PEM()
end

function _M.write(content)
  local name = os.tmpname()
  local file = assert(io.open(name, "w"))
  file:write(content)
  file:close()
  return name
end

function _M.reset()
  _G.ngx = real
  for _, name in ipairs({
    "soaig_activity", "soaig_bans", "soaig_budgets", "soaig_cache", "soaig_control", "soaig_costs", "soaig_counters",
    "soaig_findings", "soaig_findings_details", "soaig_health", "soaig_live", "soaig_metrics", "soaig_plugins",
  }) do
    real.shared[name]:flush_all()
  end
end

return _M
