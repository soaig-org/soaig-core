--- Mutual TLS: the certificate that the clients of a workspace must show, and the one
-- that the gateway shows to a service. Nothing here runs a second time for a connection
-- that stays open, except one comparison, and nothing at all for who does not use it.
local certificates = require "soaig.certificates"
local ffi = require "ffi"
local ssl = require "ngx.ssl"
local proxysslverify = require "ngx.ssl.proxysslverify"
local chain = require "resty.openssl.x509.chain"
local crl = require "resty.openssl.x509.crl"
local store = require "resty.openssl.x509.store"
local x509 = require "resty.openssl.x509"
require "resty.openssl.ssl" -- declares SSL_get_session and SSL_get_peer_cert_chain

local C = ffi.C
local sub = string.sub

ffi.cdef [[
  int SSL_SESSION_set1_id_context(SSL_SESSION *s, const unsigned char *sid_ctx, unsigned int sid_ctx_len);
  const unsigned char *SSL_SESSION_get0_id_context(const SSL_SESSION *s, unsigned int *len);
  SSL_CTX *SSL_get_SSL_CTX(const SSL *ssl);
  int SSL_CTX_set_session_id_context(SSL_CTX *ctx, const unsigned char *sid_ctx, unsigned int sid_ctx_len);
  OPENSSL_STACK *SSL_get0_verified_chain(const SSL *ssl);
  int X509_CRL_get0_by_cert(X509_CRL *crl, X509_REVOKED **ret, X509 *x);
]]

local _M = {}

-- As proxy_ssl_verify_depth in nginx.conf.
local DEPTH = 5
-- Of X509_verify_cert: "unable to get local issuer certificate".
local UNTRUSTED = 20

local revoked_entry = ffi.new("X509_REVOKED *[1]")
local context_size = ffi.new("unsigned int[1]")

--- Revocation lists in a text, or nil without any.
local function compile_revocations(text)
  local lists
  for block in (text or ""):gmatch("%-+BEGIN X509 CRL%-+.-%-+END X509 CRL%-+") do
    local list, err = crl.new(block)
    if not list then
      return nil, err
    end
    lists = lists or {}
    lists[#lists + 1] = list
  end
  if text and not lists then
    return nil, "no list"
  end
  return lists
end

--- What the clients of each workspace must respect. `context` marks the sessions of TLS
-- that began under a rule: a change of the authorities makes another one.
local function compile_rules(authorities, revocations)
  local rules = {}
  for workspace, text in pairs(authorities) do
    local parsed, err = ssl.parse_pem_cert(text)
    if not parsed then
      return nil, "authorities of the clients of workspace '" .. workspace .. "': " .. err
    end
    local revoked
    revoked, err = compile_revocations(revocations and revocations[workspace])
    if err then
      return nil, "revocations of the clients of workspace '" .. workspace .. "': " .. err
    end
    rules[workspace] = { authorities = parsed, revoked = revoked, context = ngx.sha1_bin(text) }
  end
  return rules
end

--- Names a set of rules: any other set has another name.
local function epoch_of(hosts)
  local names = {}
  for host, rule in pairs(hosts) do
    names[#names + 1] = host .. "=" .. ngx.encode_base64(rule.context)
  end
  table.sort(names)
  return ngx.sha1_bin(table.concat(names, " "))
end

--- Gives its rule to each route, and returns the rules by host. Of two workspaces that share
-- a host, the first by name chooses what the handshake asks, and the other refuses what does
-- not suit it.
local function distribute(rules, routes)
  local owners, hosts = {}, {}
  for _, route in ipairs(routes) do
    local rule, workspace = rules[route.workspace], route.workspace
    route.client_rule = rule
    for _, host in ipairs(rule and route.hosts or {}) do
      if not owners[host] or workspace < owners[host] then
        owners[host], hosts[host] = workspace, rule
      end
    end
  end
  return hosts
end

--- What the clients must show: the rules by host, and the name of their set in `epoch`. Nil
-- when no workspace asks for anything.
function _M.compile_clients(authorities, revocations, routes)
  if not authorities or not next(authorities) then
    return nil
  end
  local rules, err = compile_rules(authorities, revocations)
  if not rules then
    return nil, err
  end
  local hosts = distribute(rules, routes)
  local epoch = epoch_of(hosts)
  for _, rule in pairs(rules) do
    rule.epoch = epoch
  end
  return { hosts = hosts, epoch = epoch }
end

--- Rule of a name: of the host itself, or of the longest wildcard above it, as in the router.
local function find(hosts, name)
  local rule = hosts[name]
  local dot = name:find(".", 1, true)
  while not rule and dot do
    rule = hosts["*" .. sub(name, dot)]
    dot = name:find(".", dot + 1, true)
  end
  return rule
end

local function session()
  return C.SSL_get_session(assert(ssl.get_req_ssl_pointer()))
end

-- The set without any rule.
local OPEN = "open"
-- The set that this worker follows for its new connections. Nil until a first rule.
local current

--- Stops the sessions that began under another set: whoever resumed one would not be asked
-- for a certificate. OpenSSL then does a complete handshake. The context of nginx can only be
-- reached from a connection, so each worker changes it at the first one.
local function follow(epoch)
  if epoch == current then
    return
  end
  local ctx = C.SSL_get_SSL_CTX(assert(ssl.get_req_ssl_pointer()))
  if C.SSL_CTX_set_session_id_context(ctx, epoch, #epoch) == 1 then
    current = epoch
  end
end

local function mark(context)
  if C.SSL_SESSION_set1_id_context(session(), context, #context) ~= 1 then
    return nil, "the session is not marked"
  end
  return true
end

--- Rule of the host that the client asks for, if any.
local function rule_of_client(rules)
  local name = ssl.server_name()
  return name and find(rules.hosts, name:lower())
end

local function apply(rule, epoch)
  local ok, err = mark(rule and rule.context or epoch)
  if ok and rule then
    return ssl.verify_client(rule.authorities, DEPTH)
  end
  return ok, err
end

--- Asks the client for a certificate, during the handshake. nginx checks it, and goes on
-- even without one: refuse() answers with words, where a broken handshake says nothing.
--
-- The mark on the session has two uses. It tells refuse() which rule the certificate was
-- checked with, whatever host the requests name. And OpenSSL only resumes a session with the
-- mark of the current set: never one of a rule, so that a certificate is checked again on
-- each connection, nor one from before a change.
function _M.ask(snapshot)
  local rules = snapshot and snapshot.client_rules
  if not rules and not current then
    return
  end
  local epoch = rules and rules.epoch or OPEN
  follow(epoch)
  local ok, err = apply(rules and rule_of_client(rules), epoch)
  if not ok then
    ngx.log(ngx.ERR, "certificate of the client not asked: ", err)
    return ngx.exit(ngx.ERROR)
  end
end

local function is_marked(rule)
  local context = C.SSL_SESSION_get0_id_context(session(), context_size)
  return ffi.string(context, context_size[0]) == rule.context
end

-- Not 2, which is for a certificate that the list takes back.
local REVOKED = 1

local function is_listed(lists, certificate)
  for _, list in ipairs(lists) do
    if C.X509_CRL_get0_by_cert(list.ctx, revoked_entry, certificate) == REVOKED then
      return true
    end
  end
  return false
end

--- Tells whether an authority revoked the certificate of the client, or one between it and
-- the root. Asked for each request: a list that arrives counts for the open connections too.
local function is_revoked(lists)
  local verified = C.SSL_get0_verified_chain(assert(ssl.get_req_ssl_pointer()))
  if verified == nil then
    return true
  end
  for i = 0, C.OPENSSL_sk_num(verified) - 1 do
    if is_listed(lists, ffi.cast("X509 *", C.OPENSSL_sk_value(verified, i))) then
      return true
    end
  end
  return false
end

--- Status, code and message for a client that did not prove who it is. Nothing for the others.
function _M.refuse(rule)
  local result = ngx.var.ssl_client_verify
  if not result then
    return 403, "client_certificate_required", "This host only answers in HTTPS, to clients that have a certificate."
  end
  if not is_marked(rule) then
    follow(rule.epoch)
    return 421, "misdirected_request", "This connection was opened for another host, or before a change. Open a new one."
  end
  if result == "NONE" then
    return 403, "client_certificate_required", "This host only answers to clients that have a certificate."
  end
  if result == "SUCCESS" and rule.revoked and is_revoked(rule.revoked) then
    result = "revoked"
  end
  if result ~= "SUCCESS" then
    ngx.log(ngx.INFO, "certificate of the client refused: ", result)
    return 403, "client_certificate_refused", "The certificate of the client is not accepted here."
  end
end

local function compile_authorities(text)
  local trusted, err = store.new()
  if not trusted then
    return nil, err
  end
  for block in text:gmatch("%-+BEGIN CERTIFICATE%-+.-%-+END CERTIFICATE%-+") do
    local ok, authority
    authority, err = x509.new(block)
    if not authority then
      return nil, err
    end
    ok, err = trusted:add(authority)
    if not ok then
      return nil, err
    end
  end
  return trusted
end

--- Whom a service must be signed by, when it is not a public authority, and what they
-- revoked. The name is for the logs.
function _M.compile_trust(name, authorities, revocations)
  local trusted, err = compile_authorities(authorities)
  if not trusted then
    return nil, "authorities of " .. name .. ": " .. err
  end
  local revoked
  revoked, err = compile_revocations(revocations)
  if err then
    return nil, "revocations of " .. name .. ": " .. err
  end
  return { name = name, authorities = trusted, revoked = revoked }
end

--- Chooses the certificate that the gateway shows to the service of the request. Returns
-- nil and a message when it is missing: the service must not see an unknown client.
function _M.identify(ctx)
  local service = ctx.service
  local name = service.client_certificate
  ctx.identity = name and certificates.of_client(service.workspace, name)
  if name and not ctx.identity then
    return nil, "the client certificate " .. name .. " is missing"
  end
  return true
end

--- Gives the certificate to nginx, or takes back the one of a previous service.
function _M.present(ctx)
  local identity = ctx.identity
  if identity or ctx.presented then
    ngx.var.soaig_client_certificate = identity and identity.certificate or ""
    ngx.var.soaig_client_key = identity and identity.key or ""
    ctx.presented = identity
  end
end

local function check(trust)
  local leaf, err = proxysslverify.get_verify_cert()
  if not leaf then
    return nil, err
  end
  leaf, err = x509.dup(ffi.cast("X509*", leaf))
  if not leaf then
    return nil, err
  end
  if trust.revoked and is_listed(trust.revoked, leaf.ctx) then
    return nil, "revoked"
  end
  local received = C.SSL_get_peer_cert_chain(assert(ssl.get_upstream_ssl_pointer()))
  return trust.authorities:verify(leaf, received ~= nil and chain.dup(received) or nil, false, nil, "ssl_server")
end

--- Checks the certificate of a service that has authorities of its own, in place of the
-- public ones. nginx then compares the name, as it does for the others.
function _M.verify_service(ctx)
  local trust = ctx and ctx.service.trust
  if not trust then
    return
  end
  local ok, err = check(trust)
  if not ok then
    ngx.log(ngx.ERR, "certificate of ", trust.name, " refused: ", err)
  end
  assert(proxysslverify.set_verify_result(ok and 0 or UNTRUSTED))
end

return _M
