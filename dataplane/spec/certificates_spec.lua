local cjson = require "cjson.safe"
local secrets = require "soaig.secrets"

local certificate = helpers.certificate

describe("certificates", function()
  local certificates, root, request, name, failure, unusable_key, calls

  local function put(folder, cert, key)
    os.execute("mkdir -p " .. root .. "/" .. folder)
    for file, content in pairs({ ["tls.crt"] = cert, ["tls.key"] = key }) do
      local handle = assert(io.open(root .. "/" .. folder .. "/" .. file, "w"))
      handle:write(content)
      handle:close()
    end
  end

  local function chosen(host)
    name, calls = host, {}
    certificates.choose()
    return calls.cert
  end

  setup(function()
    local real = require "ngx.ssl"
    package.loaded["ngx.ssl"] = {
      parse_pem_cert = real.parse_pem_cert,
      parse_pem_priv_key = function(text)
        if unusable_key then
          return nil, "no memory"
        end
        return real.parse_pem_priv_key(text)
      end,
      server_name = function() return name end,
      clear_certs = function() return not failure, failure end,
      set_cert = function(value) calls.cert = value return true end,
      set_priv_key = function(value) calls.key = value return true end,
    }
    certificates = helpers.fresh("soaig.certificates")
    package.loaded["ngx.ssl"] = real
  end)

  before_each(function()
    root = os.tmpname()
    os.remove(root)
    failure, unusable_key = nil, false
    request = helpers.request()
  end)
  after_each(function()
    os.execute("rm -r " .. root .. " 2>/dev/null")
    certificates.scan(root)
    helpers.reset()
  end)

  it("chooses by name, then by wildcard", function()
    put("a", certificate({ "api.test", "*.api.test" }))
    put("b", certificate({ "Other.test", "x.api.test" }))
    certificates.init(root)
    local a, b = chosen("api.test"), chosen("other.test")
    assert.is_not_nil(a)
    assert.is_not_nil(calls.key)
    assert.is_not_nil(b)
    assert.not_equal(a, b)
    assert.equal(a, chosen("Y.api.test"))
    assert.equal(b, chosen("x.api.test"))
    for _, host in ipairs({ "a.b.api.test", "test", "unknown.test" }) do
      assert.is_nil(chosen(host))
    end
    assert.is_nil(chosen(nil))
  end)

  it("follows changes, and keeps a good certificate", function()
    certificates.init(nil)
    certificates.init_worker(nil)
    assert.is_nil(request.timer.callback)
    put("a", certificate({ "api.test" }))
    certificates.init_worker(root)
    local tick = request.timer.callback
    tick(true)
    assert.is_nil(chosen("api.test"))
    tick(false)
    local first = chosen("api.test")
    assert.is_not_nil(first)
    tick(false)
    assert.equal(first, chosen("api.test"))

    local cert, key = certificate({ "api.test" })
    put("a", cert, "broken")
    tick(false)
    assert.equal(first, chosen("api.test"))
    put("a", "broken", key)
    tick(false)
    put("a", cert, (select(2, certificate({ "api.test" }))))
    tick(false)
    assert.matches("does not match", request.logs[#request.logs].message)
    os.remove(root .. "/a/tls.key")
    tick(false)
    assert.matches("not read", request.logs[#request.logs].message)
    assert.equal(first, chosen("api.test"))

    put("a", cert, key)
    tick(false)
    assert.not_equal(first, chosen("api.test"))
    os.execute("rm -r " .. root .. "/a")
    tick(false)
    assert.is_nil(chosen("api.test"))
  end)

  it("uses the certificates of the control plane", function()
    local path = root .. "/certificates.json"
    local function receive(content)
      os.execute("mkdir -p " .. root)
      local handle = assert(io.open(path, "w"))
      handle:write(type(content) == "table" and cjson.encode({ certificates = content }) or content)
      handle:close()
      certificates.receive(path)
    end
    local function item(hosts, names)
      local cert, key = certificate(names or hosts)
      return { hosts = hosts, chain = cert, key = key }
    end

    certificates.init(nil, path)
    assert.is_nil(chosen("shop.test"))
    receive({ item({ "shop.test", "*.shop.test" }, { "shop.test", "*.shop.test", "other.test" }), item({ "shop.test" }) })
    local first = chosen("shop.test")
    assert.is_not_nil(first)
    assert.equal(first, chosen("A.shop.test"))
    assert.is_nil(chosen("other.test")) -- the certificate names it, the workspace does not have it

    -- The same content changes nothing, and a damaged file neither.
    certificates.init_worker(nil, path)
    request.timer.callback(false)
    receive("{")
    assert.matches("not read", request.logs[#request.logs].message)
    assert.equal(first, chosen("shop.test"))

    -- A broken certificate leaves the previous one, for its hosts only.
    local broken = item({ "shop.test" })
    broken.key = "broken"
    receive({ broken })
    assert.equal(first, chosen("shop.test"))
    assert.is_nil(chosen("a.shop.test"))
    receive({ broken, item({ "shop.test" }) })
    assert.not_equal(first, chosen("shop.test"))

    -- A file of the gateway wins.
    local before = chosen("shop.test")
    put("a", certificate({ "shop.test" }))
    certificates.scan(root)
    assert.is_not_nil(chosen("shop.test"))
    assert.not_equal(before, chosen("shop.test"))
    os.execute("rm -r " .. root .. "/a")
    certificates.scan(root)
    assert.equal(before, chosen("shop.test"))

    receive({})
    assert.is_nil(chosen("shop.test"))
  end)

  describe("for a service", function()
    local path, folder

    local function receive(cert, key)
      os.execute("mkdir -p " .. root)
      local handle = assert(io.open(path, "w"))
      local clients = cert and { { workspace = "shop", name = "partner", chain = cert, key = key } }
      handle:write(cjson.encode({ certificates = {}, clients = clients }))
      handle:close()
      certificates.receive(path)
      return certificates.of_client("shop", "partner")
    end

    before_each(function()
      path, folder = root .. "/certificates.json", root .. "/secrets"
      os.execute("mkdir -p " .. folder .. "/shop")
      secrets.init(folder)
    end)
    after_each(function()
      receive()
      secrets.init(nil)
    end)

    it("comes from the control plane", function()
      local cert, key = certificate({ "gateway" })
      local client = receive(cert, key)
      assert.equal("data:" .. cert, client.certificate)
      assert.equal("data:" .. key, client.key)
      assert.is_nil(certificates.of_client("other", "partner"))
      -- A broken one leaves the previous one, and its key is not in the log.
      assert.equal(client, receive(cert, "broken"))
      assert.matches("client certificate shop/partner refused", request.logs[#request.logs - 1].message)
      assert.equal(client, receive(cert, key))
      assert.not_equal(client.id, receive(certificate({ "gateway" })).id)
      assert.is_nil(receive())
    end)

    it("comes first from the secrets of the gateway", function()
      local received = receive(certificate({ "gateway" }))
      local cert, key = certificate({ "gateway" })
      local function put_secret(text)
        local handle = assert(io.open(folder .. "/shop/partner", "w"))
        handle:write(text)
        handle:close()
        secrets.init(folder)
      end
      put_secret(cert .. key)
      local client = certificates.of_client("shop", "partner")
      assert.not_equal(received.id, client.id)
      assert.equal(client, certificates.of_client("shop", "partner"))
      put_secret("broken")
      assert.equal(client, certificates.of_client("shop", "partner"))
    end)
  end)

  it("tells when the files expire", function()
    certificates.init(nil)
    assert.same({}, certificates.report())
    put("a", certificate({ "*.api.test", "other.test" }))
    certificates.init(root, nil, root .. "/a/tls.crt")
    local report = certificates.report()
    assert.equal(2, #report)
    for _, item in ipairs(report) do
      assert.equal("*.api.test", item.host)
      assert.is_true(math.abs(item.expires_at - ngx.time() - 3600) < 10)
    end
    put("b", certificate({}))
    certificates.init(nil, nil, root .. "/b/tls.crt")
    assert.equal("default", certificates.report()[1].host)
    certificates.init(nil, nil, root .. "/missing")
    assert.equal(1, #certificates.report())
    certificates.init(nil)
  end)

  it("proves to an authority that it serves a host", function()
    local path, proof = root .. "/certificates.json", "/.well-known/acme-challenge/to_k-en"
    assert.is_nil(certificates.proof("shop.test", proof))
    os.execute("mkdir -p " .. root)
    local handle = assert(io.open(path, "w"))
    handle:write(cjson.encode({ certificates = {}, challenges = { ["shop.test"] = "print" } }))
    handle:close()
    certificates.init(nil, path, nil, true)
    assert.is_nil(certificates.proof("shop.test", proof)) -- this gateway has no HTTPS
    certificates.init(nil, path)
    assert.equal("to_k-en.print", certificates.proof("shop.test", proof))
    assert.is_nil(certificates.proof("other.test", proof))
    for _, other in ipairs({ "/", "/.well-known/acme-challenge/", proof .. "/x", "/x" .. proof }) do
      assert.is_nil(certificates.proof("shop.test", other))
    end
  end)

  it("refuses files that nginx cannot use", function()
    local cert, key = certificate({ "api.test" })
    local truncated = cert .. "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
    for _, text in ipairs({ truncated, cert }) do
      unusable_key = text == cert
      put("a", text, key)
      certificates.scan(root)
      assert.matches("refused", request.logs[#request.logs].message)
      assert.is_nil(chosen("api.test"))
    end
    os.execute("rm " .. root .. "/a/tls.crt && mkdir " .. root .. "/a/tls.crt")
    certificates.scan(root)
    assert.matches("not read", request.logs[#request.logs].message)
  end)

  it("ends the handshake when the certificate cannot be used", function()
    put("a", certificate({ "api.test" }))
    certificates.init(root)
    failure = "no memory"
    chosen("api.test")
    assert.equal(ngx.ERROR, request.exited)
  end)
end)
