local ffi = require "ffi"
local bn = require "resty.openssl.bn"
local real_ssl = require "ngx.ssl"
local store = require "resty.openssl.x509.store"
require "resty.openssl.ssl" -- declares SSL_SESSION

ffi.cdef [[
  SSL_SESSION *SSL_SESSION_new(void);
  int SSL_set_session(SSL *ssl, SSL_SESSION *session);
  void SSL_SESSION_free(SSL_SESSION *session);
  const SSL_METHOD *TLS_method(void);
  SSL_CTX *SSL_CTX_new(const SSL_METHOD *method);
  SSL *SSL_new(SSL_CTX *ctx);
  int SSL_CTX_use_certificate(SSL_CTX *ctx, X509 *x);
  int SSL_CTX_use_PrivateKey(SSL_CTX *ctx, EVP_PKEY *key);
  long SSL_CTX_ctrl(SSL_CTX *ctx, int command, long number, void *pointer);
  void SSL_CTX_set_verify(SSL_CTX *ctx, int mode, void *callback);
  int BIO_new_bio_pair(BIO **one, size_t size, BIO **other, size_t other_size);
  void SSL_set_bio(SSL *ssl, BIO *read, BIO *write);
  void SSL_set_accept_state(SSL *ssl);
  void SSL_set_connect_state(SSL *ssl);
  int SSL_do_handshake(SSL *ssl);
  SSL_SESSION *SSL_get1_session(SSL *ssl);
]]

local SSL_CTRL_SET_MAX_PROTO_VERSION, TLS1_2 = 124, 0x0303
local SSL_CTRL_SET_VERIFY_CERT_STORE = 106

--- One side of a connection. In TLS 1.2, the session is known at the end of the handshake.
local function side(identity)
  local ctx = ffi.C.SSL_CTX_new(ffi.C.TLS_method())
  assert(ffi.C.SSL_CTX_ctrl(ctx, SSL_CTRL_SET_MAX_PROTO_VERSION, TLS1_2, nil) == 1)
  assert(ffi.C.SSL_CTX_use_certificate(ctx, identity.certificate.ctx) == 1)
  assert(ffi.C.SSL_CTX_use_PrivateKey(ctx, identity.key.ctx) == 1)
  return ctx
end

--- Connects both sides in memory, with a session to resume if any.
local function handshake(server, client, session)
  local accepting, connecting, bios = ffi.C.SSL_new(server), ffi.C.SSL_new(client), ffi.new("BIO *[2]")
  assert(ffi.C.BIO_new_bio_pair(bios, 0, bios + 1, 0) == 1)
  ffi.C.SSL_set_bio(accepting, bios[0], bios[0])
  ffi.C.SSL_set_bio(connecting, bios[1], bios[1])
  ffi.C.SSL_set_accept_state(accepting)
  ffi.C.SSL_set_connect_state(connecting)
  if session then
    assert(ffi.C.SSL_set_session(connecting, session) == 1)
  end
  local accepted, connected
  for _ = 1, 5 do
    connected = ffi.C.SSL_do_handshake(connecting)
    accepted = ffi.C.SSL_do_handshake(accepting)
  end
  assert(accepted == 1 and connected == 1)
  return accepting, ffi.C.SSL_get1_session(connecting)
end

--- A connection of OpenSSL with a session, as after a handshake.
local function connection()
  local ssl = ffi.C.SSL_new(ffi.C.SSL_CTX_new(ffi.C.TLS_method()))
  assert(ffi.C.SSL_set_session(ssl, ffi.C.SSL_SESSION_new()) == 1)
  return ssl
end

--- The side of the server, once it checked this client with this root.
local function check(client, root)
  local server, trusted = side(root), store.new()
  trusted:add(root.certificate)
  ffi.C.SSL_CTX_set_verify(server, 1, nil)
  -- 1 gives the store a reference of its own.
  assert(ffi.C.SSL_CTX_ctrl(server, SSL_CTRL_SET_VERIFY_CERT_STORE, 1, trusted.ctx) == 1)
  return (handshake(server, side(client)))
end

describe("mutual TLS", function()
  local mtls, certificates, request, calls, state

  setup(function()
    -- What needs a request.
    package.loaded["ngx.ssl"] = setmetatable({
      get_req_ssl_pointer = function() return state.connection end,
      get_upstream_ssl_pointer = function() return state.connection end,
      server_name = function() return state.name end,
      verify_client = function(authorities, depth)
        calls.asked, calls.depth = authorities, depth
        return not state.failure, state.failure
      end,
    }, { __index = real_ssl })
    package.loaded["ngx.ssl.proxysslverify"] = {
      get_verify_cert = function() return state.leaf, not state.leaf and "no certificate" or nil end,
      set_verify_result = function(result) calls.result = result return true end,
    }
    certificates = require "soaig.certificates"
    mtls = helpers.fresh("soaig.mtls")
    package.loaded["ngx.ssl"], package.loaded["ngx.ssl.proxysslverify"] = real_ssl, nil
  end)

  teardown(function() package.loaded["soaig.mtls"] = nil end)

  before_each(function()
    calls, state = {}, { connection = connection() }
    request = helpers.request()
  end)
  after_each(helpers.reset)

  describe("rules of the clients", function()
    local one, two = helpers.certificate({ "one" }), helpers.certificate({ "two" })

    it("do not exist without authorities", function()
      assert.is_nil(mtls.compile_clients(nil, nil, {}))
      assert.is_nil(mtls.compile_clients({}, nil, {}))
    end)

    it("follow the hosts of the routes", function()
      local routes = {
        { workspace = "b", hosts = { "shared.test", "b.test" } }, { workspace = "a", hosts = { "shared.test" } },
        { workspace = "b", hosts = { "shared.test" } }, { workspace = "open", hosts = { "open.test" } }, { workspace = "a" },
      }
      local hosts = mtls.compile_clients({ a = one, b = two }, nil, routes).hosts
      assert.equal(routes[1].client_rule, hosts["b.test"])
      assert.equal(routes[2].client_rule, hosts["shared.test"])
      assert.equal(routes[2].client_rule, routes[5].client_rule)
      assert.not_equal(routes[1].client_rule.context, routes[2].client_rule.context)
      assert.is_nil(routes[4].client_rule)
      assert.is_nil(hosts["open.test"])
    end)

    it("have another name when a host or an authority changes", function()
      local function epoch(authority, ...)
        return mtls.compile_clients({ a = authority }, nil, { { workspace = "a", hosts = { ... } } }).epoch
      end
      assert.equal(epoch(one, "x.test", "y.test"), epoch(one, "y.test", "x.test"))
      assert.not_equal(epoch(one, "x.test"), epoch(one, "x.test", "y.test"))
      assert.not_equal(epoch(one, "x.test"), epoch(two, "x.test"))
    end)

    it("are refused with a damaged authority", function()
      local rules, err = mtls.compile_clients({ a = "x" }, nil, {})
      assert.is_nil(rules)
      assert.matches("^authorities of the clients of workspace 'a': ", err)
    end)
  end)

  describe("handshake with a client", function()
    local rules, snapshot

    before_each(function()
      local routes = { { workspace = "a", hosts = { "api.test", "*.api.test", "*.b.api.test" } } }
      local compiled = mtls.compile_clients({ a = helpers.certificate({ "ca" }) }, nil, routes)
      rules = compiled.hosts
      rules["*.b.api.test"] = { authorities = "b", context = "b" }
      snapshot = { client_rules = compiled }
    end)

    it("asks for a certificate on the hosts that need one", function()
      for name, host in pairs({ ["API.test"] = "api.test", ["x.y.api.test"] = "*.api.test", ["x.b.api.test"] = "*.b.api.test" }) do
        state.name, calls = name, {}
        mtls.ask(snapshot)
        assert.equal(rules[host].authorities, calls.asked)
        assert.equal(5, calls.depth)
      end
      calls = {}
      for _, name in ipairs({ "other.test", "test" }) do
        state.name = name
        mtls.ask(snapshot)
      end
      state.name = nil
      mtls.ask(snapshot)
      state.name = "api.test"
      mtls.ask({})
      mtls.ask(nil)
      assert.is_nil(calls.asked)
      assert.is_nil(request.exited)
    end)

    it("ends when it cannot ask", function()
      state.name, state.failure = "api.test", "no memory"
      mtls.ask(snapshot)
      assert.equal(ngx.ERROR, request.exited)
      assert.matches("no memory", request.logs[1].message)
    end)

    it("ends when the session cannot be marked", function()
      state.name = "api.test"
      rules["api.test"].context = ("x"):rep(33) -- OpenSSL holds 32 bytes
      mtls.ask(snapshot)
      assert.equal(ngx.ERROR, request.exited)
      assert.matches("not marked", request.logs[1].message)
    end)

    it("lets in the clients that proved who they are", function()
      local rule = rules["api.test"]
      local function refuse(result)
        ngx.var.ssl_client_verify = result
        return { mtls.refuse(rule) }
      end
      assert.same({ 403, "client_certificate_required" }, { unpack(refuse(nil), 1, 2) })
      -- Opened for a host that asks for nothing, or that has other authorities.
      assert.same({ 421, "misdirected_request" }, { unpack(refuse("SUCCESS"), 1, 2) })
      state.name = "x.b.api.test"
      mtls.ask(snapshot)
      assert.equal(421, refuse("SUCCESS")[1])

      state.name = "api.test"
      mtls.ask(snapshot)
      assert.same({}, refuse("SUCCESS"))
      assert.same({ 403, "client_certificate_required" }, { unpack(refuse("NONE"), 1, 2) })
      assert.same({ 403, "client_certificate_refused" }, { unpack(refuse("FAILED:expired"), 1, 2) })
    end)
  end)

  it("stops the sessions that began under other rules", function()
    local _, _, identity = helpers.certificate({ "a.test" })
    local server, client = side(identity), side(identity)
    local function is_resumed(session)
      local accepted, next_session = handshake(server, client, session)
      state.connection = accepted
      return ffi.C.SSL_session_reused(accepted) == 1, next_session
    end
    local _, former = handshake(server, client)
    assert.is_true(is_resumed(former))
    ngx.var.ssl_client_verify = "NONE"
    assert.equal(421, (mtls.refuse({ context = "a", epoch = "one" })))
    local resumed, session = is_resumed(former)
    assert.is_false(resumed)

    -- A handshake is enough, on any host. The other sessions go on.
    mtls.ask({ client_rules = { hosts = {}, epoch = "one" } })
    assert.is_true(is_resumed(session))
    mtls.ask({ client_rules = { hosts = {}, epoch = "two" } })
    assert.is_false(is_resumed(session))
    assert.is_nil(request.exited)

    -- Without rules for a while, then with the same ones.
    local function session_after(snapshot)
      mtls.ask(snapshot)
      return select(2, handshake(server, client))
    end
    local before = session_after({ client_rules = { hosts = {}, epoch = "two" } })
    local between = session_after({})
    assert.is_false(is_resumed(before))
    assert.is_true(is_resumed(between))
    mtls.ask({ client_rules = { hosts = {}, epoch = "two" } })
    assert.is_false(is_resumed(between))
  end)

  describe("revoked certificates", function()
    local text, _, root = helpers.certificate({ "root" })
    local _, _, middle = helpers.certificate({ "middle" }, root)
    local _, _, client = helpers.certificate({ "client" }, root)
    local _, _, distant = helpers.certificate({ "distant" }, middle)
    local _, _, other = helpers.certificate({ "other" }, root)

    local function refuse(identity, lists)
      local rules = assert(mtls.compile_clients({ a = text }, lists and { a = lists }, { { workspace = "a", hosts = { "a.test" } } }))
      state.connection, state.name = check(identity, root), "a.test"
      mtls.ask({ client_rules = rules })
      ngx.var.ssl_client_verify = "SUCCESS"
      return select(2, mtls.refuse(rules.hosts["a.test"]))
    end

    for index, identity in ipairs({ root, middle, client, distant, other }) do
      identity.certificate:set_serial_number(bn.new(100 + index))
    end
    for _, signed in ipairs({ { root, root }, { middle, root }, { client, root }, { distant, middle }, { other, root } }) do
      signed[1].certificate:sign(signed[2].key)
    end

    it("are refused", function()
      assert.is_nil(refuse(client))
      assert.is_nil(refuse(client, helpers.revoke(root)))
      assert.is_nil(refuse(client, helpers.revoke(root, other)))
      -- The same number from another authority is another certificate.
      assert.is_nil(refuse(client, helpers.revoke(middle, client)))
      assert.equal("client_certificate_refused", refuse(client, helpers.revoke(root, other, client)))
      assert.matches("revoked", request.logs[1].message)
      assert.equal("client_certificate_refused", refuse(client, helpers.revoke(middle) .. helpers.revoke(root, client)))
    end)

    it("are refused when nobody knows what was checked", function()
      local rule = { context = "a", revoked = {} }
      state.name = "a.test"
      mtls.ask({ client_rules = { hosts = { ["a.test"] = rule }, epoch = "a" } })
      ngx.var.ssl_client_verify = "SUCCESS"
      assert.equal(403, (mtls.refuse(rule)))
    end)

    it("come from lists that are read when the configuration is loaded", function()
      for _, lists in ipairs({ "x", "-----BEGIN X509 CRL-----\nx\n-----END X509 CRL-----" }) do
        local rules, err = mtls.compile_clients({ a = text }, { a = lists }, {})
        assert.is_nil(rules)
        assert.matches("^revocations of the clients of workspace 'a': ", err)
      end
    end)
  end)

  describe("certificate for a service", function()
    local real_of_client

    before_each(function()
      real_of_client = certificates.of_client
      certificates.of_client = function(workspace, name)
        return name == "partner" and { certificate = workspace .. "-cert", key = "key" } or nil
      end
    end)
    after_each(function() certificates.of_client = real_of_client end)

    it("is given to nginx, and taken back for the next service", function()
      local ctx = { service = { workspace = "shop" } }
      assert.is_true(mtls.identify(ctx))
      mtls.present(ctx)
      assert.is_nil(ngx.var.soaig_client_certificate)

      ctx.service.client_certificate = "partner"
      assert.is_true(mtls.identify(ctx))
      mtls.present(ctx)
      assert.equal("shop-cert", ngx.var.soaig_client_certificate)
      assert.equal("key", ngx.var.soaig_client_key)

      ctx.service = { workspace = "shop" }
      assert.is_true(mtls.identify(ctx))
      mtls.present(ctx)
      assert.equal("", ngx.var.soaig_client_certificate)
      assert.equal("", ngx.var.soaig_client_key)
    end)

    it("is needed", function()
      local ok, err = mtls.identify({ service = { workspace = "shop", client_certificate = "other" } })
      assert.is_nil(ok)
      assert.equal("the client certificate other is missing", err)
    end)
  end)

  describe("authorities of a service", function()
    local authority, _, issuer = helpers.certificate({ "ca" })
    local ctx

    before_each(function()
      ctx = { service = { trust = assert(mtls.compile_trust("service 'orders'", helpers.certificate({ "x" }) .. authority)) } }
    end)

    it("must be certificates", function()
      local trust, err = mtls.compile_trust("service 'orders'", "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----")
      assert.is_nil(trust)
      assert.matches("^authorities of service 'orders': ", err)
    end)

    it("must have lists that can be read", function()
      local trust, err = mtls.compile_trust("service 'orders'", authority, "x")
      assert.is_nil(trust)
      assert.equal("revocations of service 'orders': no list", err)
    end)

    it("refuse what they revoked", function()
      local _, _, kept = helpers.certificate({ "orders.test" }, issuer)
      local _, _, stolen = helpers.certificate({ "orders.test" }, issuer)
      stolen.certificate:set_serial_number(bn.new(7))
      ctx.service.trust = assert(mtls.compile_trust("service 'orders'", authority, helpers.revoke(issuer, stolen)))
      state.leaf = kept.certificate.ctx
      mtls.verify_service(ctx)
      assert.equal(0, calls.result)
      state.leaf = stolen.certificate.ctx
      mtls.verify_service(ctx)
      assert.equal(20, calls.result)
      assert.matches("certificate of service 'orders' refused: revoked", request.logs[1].message)
    end)

    it("accept what they signed", function()
      local _, _, leaf = helpers.certificate({ "orders.test" }, issuer)
      state.leaf = leaf.certificate.ctx
      mtls.verify_service(ctx)
      assert.equal(0, calls.result)
    end)

    it("refuse the rest", function()
      local _, _, stranger = helpers.certificate({ "orders.test" })
      state.leaf = stranger.certificate.ctx
      mtls.verify_service(ctx)
      assert.equal(20, calls.result)
      assert.matches("certificate of service 'orders' refused", table.concat({ request.logs[1].message }))
      state.leaf, calls = nil, {}
      mtls.verify_service(ctx)
      assert.equal(20, calls.result)
    end)

    it("leave the other services to nginx", function()
      mtls.verify_service(nil)
      mtls.verify_service({ service = {} })
      assert.is_nil(calls.result)
    end)
  end)
end)
