--- Mutual TLS: the certificate that the clients of a workspace must show, and the one
-- that the gateway shows to a service. Nothing here runs a second time for a connection
-- that stays open, except one comparison, and nothing at all for who does not use it.
local certificates = require "soaig.certificates"
local ffi = require "ffi"
local ssl = require "ngx.ssl"
local proxysslverify = require "ngx.ssl.proxysslverify"
local chain = require "resty.openssl.x509.chain"
local store = require "resty.openssl.x509.store"
local x509 = require "resty.openssl.x509"
require "resty.openssl.ssl" -- declares SSL_get_session and SSL_get_peer_cert_chain

local C = ffi.C
local sub = string.sub

ffi.cdef [[
  int SSL_SESSION_set1_id_context(SSL_SESSION *s, const unsigned char *sid_ctx, unsigned int sid_ctx_len);
  const unsigned char *SSL_SESSION_get0_id_context(const SSL_SESSION *s, unsigned int *len);
  SSL_CTX *SSL_get_SSL_CTX(const SSL *ssl);
  int SSL_CTX_remove_session(SSL_CTX *ctx, SSL_SESSION *session);
]]

local _M = {}

-- As proxy_ssl_verify_depth in nginx.conf.
local DEPTH = 5
-- Of X509_verify_cert: "unable to get local issuer certificate".
local UNTRUSTED = 20

local context_size = ffi.new("unsigned int[1]")

--- What the clients of each workspace must respect. `context` marks the sessions of TLS
-- that began under a rule: a change of the authorities makes another one.
local function compile_rules(authorities)
  local rules = {}
  for workspace, text in pairs(authorities) do
    local parsed, err = ssl.parse_pem_cert(text)
    if not parsed then
      return nil, "authorities of the clients of workspace '" .. workspace .. "': " .. err
    end
    rules[workspace] = { authorities = parsed, context = ngx.sha1_bin(text) }
  end
  return rules
end

--- Gives its rule to each route, and returns the rules by host, or nil when no workspace
-- has one. Of two workspaces that share a host, the first by name chooses what the
-- handshake asks, and the other refuses what does not suit it.
function _M.compile_clients(authorities, routes)
  if not authorities or not next(authorities) then
    return nil
  end
  local rules, err = compile_rules(authorities)
  if not rules then
    return nil, err
  end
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

--- Asks the client for a certificate, during the handshake. nginx checks it, and goes on
-- even without one: refuse() answers with words, where a broken handshake says nothing.
--
-- The mark on the session has two uses. It tells refuse() which rule the certificate was
-- checked with, whatever host the requests name. And OpenSSL never resumes a session with
-- the mark of another place: a certificate is checked again on each connection.
function _M.ask(snapshot)
  local hosts = snapshot and snapshot.client_rules
  local name = hosts and ssl.server_name()
  local rule = name and find(hosts, name:lower())
  if not rule then
    return
  end
  local ok, err = ssl.verify_client(rule.authorities, DEPTH)
  if ok and C.SSL_SESSION_set1_id_context(session(), rule.context, #rule.context) ~= 1 then
    ok, err = false, "the session is not marked"
  end
  if not ok then
    ngx.log(ngx.ERR, "certificate of the client not asked: ", err)
    return ngx.exit(ngx.ERROR)
  end
end

local function is_marked(rule)
  local context = C.SSL_SESSION_get0_id_context(session(), context_size)
  return ffi.string(context, context_size[0]) == rule.context
end

--- Removes the session of the request from the cache that the workers share. The client
-- would otherwise resume it for the next connection, without the question for a certificate.
local function forget_session()
  C.SSL_CTX_remove_session(C.SSL_get_SSL_CTX(assert(ssl.get_req_ssl_pointer())), session())
end

--- Status, code and message for a client that did not prove who it is. Nothing for the others.
function _M.refuse(rule)
  local result = ngx.var.ssl_client_verify
  if not result then
    return 403, "client_certificate_required", "This host only answers in HTTPS, to clients that have a certificate."
  end
  if not is_marked(rule) then
    forget_session()
    return 421, "misdirected_request", "This connection was opened for another host, or before a change. Open a new one."
  end
  if result == "NONE" then
    return 403, "client_certificate_required", "This host only answers to clients that have a certificate."
  end
  if result ~= "SUCCESS" then
    ngx.log(ngx.INFO, "certificate of the client refused: ", result)
    return 403, "client_certificate_refused", "The certificate of the client is not accepted here."
  end
end

--- Authorities of a service, ready to check its certificate.
function _M.compile_authorities(text)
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

local function check(trusted)
  local leaf, err = proxysslverify.get_verify_cert()
  if not leaf then
    return nil, err
  end
  leaf, err = x509.dup(ffi.cast("X509*", leaf))
  if not leaf then
    return nil, err
  end
  local received = C.SSL_get_peer_cert_chain(assert(ssl.get_upstream_ssl_pointer()))
  return trusted:verify(leaf, received ~= nil and chain.dup(received) or nil, false, nil, "ssl_server")
end

--- Checks the certificate of a service that has authorities of its own, in place of the
-- public ones. nginx then compares the name, as it does for the others.
function _M.verify_service(ctx)
  local trusted = ctx and ctx.service.trusted
  if not trusted then
    return
  end
  local ok, err = check(trusted)
  if not ok then
    ngx.log(ngx.ERR, "certificate of service ", ctx.service.name, " refused: ", err)
  end
  assert(proxysslverify.set_verify_result(ok and 0 or UNTRUSTED))
end

return _M
