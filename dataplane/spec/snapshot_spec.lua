local plugins = require "soaig.plugins"
local snapshot = require "soaig.snapshot"

local function service(options)
  local s = {
    id = "s1", name = "orders", workspace = "default", protocol = "http", host = "orders.local", port = 8080,
    path = "/", retries = 2, connect_timeout = 1000, write_timeout = 2000, read_timeout = 3500,
  }
  for key, value in pairs(options or {}) do
    s[key] = value
  end
  return s
end

local function route(options)
  local r = { id = "r1", name = "orders", workspace = "default", service = "s1", paths = { "/orders" }, strip_path = true }
  for key, value in pairs(options or {}) do
    r[key] = value
  end
  return r
end

describe("snapshot.sequence", function()
  local function names(targets)
    local out = {}
    for i, target in ipairs(snapshot.sequence(targets)) do
      out[i] = target.host
    end
    return table.concat(out, " ")
  end

  it("spreads weights evenly", function()
    assert.equal("a a b a c a a", names({ { host = "a", weight = 5 }, { host = "b", weight = 1 }, { host = "c", weight = 1 } }))
  end)

  it("reduces weights", function()
    assert.equal("a b", names({ { host = "a", weight = 50 }, { host = "b", weight = 50 } }))
  end)

  it("drains targets of weight 0", function()
    assert.equal("b", names({ { host = "a", weight = 0 }, { host = "b", weight = 7 } }))
    assert.equal("", names({ { host = "a", weight = 0 } }))
  end)

  it("defaults to a weight of 1", function()
    assert.equal("a b", names({ { host = "a" }, { host = "b" } }))
  end)
end)

describe("snapshot.build", function()
  it("refuses other formats", function()
    for _, document in ipairs({ false, "text", {}, { format = 5 } }) do
      local built, err = snapshot.build(document)
      assert.is_nil(built)
      assert.equal("unsupported snapshot format", err)
    end
  end)

  it("accepts an empty configuration", function()
    local built = snapshot.build({ format = 1, version = 3 })
    assert.equal(3, built.version)
    assert.is_nil(built.router:match("h", "/", "GET", function() end))
    assert.same({}, built.global_plan)
  end)

  it("links routes to services", function()
    local built = snapshot.build({ format = 1, version = 1, services = { service({ max_body_size = 5 }) }, routes = { route() } })
    local found = built.router:match("h", "/orders/1", "GET", function() end)
    assert.equal("orders.local:8080", found.service.host_header)
    assert.equal(1, found.connect_timeout)
    assert.equal(2, found.write_timeout)
    assert.equal(3.5, found.read_timeout)
    assert.equal(2, found.retries)
    assert.equal(5, found.service.max_body_size)
    assert.is_false(found.service.tls)
    assert.equal("orders.local", found.service.targets[1].host)
  end)

  it("indexes consumers by their own identifier, in each workspace", function()
    local a = { id = "1", name = "a", custom_id = "x", workspace = "one" }
    local b = { id = "2", name = "b", custom_id = "x", workspace = "two" }
    local built = snapshot.build({ format = 1, consumers = { ["1"] = a, ["2"] = b, ["3"] = { id = "3", workspace = "two" } } })
    assert.same({ one = { x = a }, two = { x = b } }, built.custom_ids)
  end)

  it("omits default ports from the host header", function()
    for _, case in ipairs({
      { "http", 80, "orders.local" }, { "https", 443, "orders.local" }, { "https", 80, "orders.local:80" },
      { "grpc", 443, "orders.local:443" }, { "grpcs", 443, "orders.local" },
    }) do
      local built = snapshot.build({
        format = 1, version = 1, services = { service({ protocol = case[1], port = case[2] }) }, routes = { route() },
      })
      assert.equal(case[3], built.routes[1].service.host_header)
    end
  end)

  it("prepares mutual TLS", function()
    local authority, _, issuer = helpers.certificate({ "ca.test" })
    local document = {
      format = 2, routes = { route({ hosts = { "a.test" } }) }, client_authorities = { default = authority },
      services = { service({ protocol = "https", client_certificate = "partner", authorities = authority }) },
    }
    local built = snapshot.build(document)
    assert.equal(built.routes[1].client_rule, built.client_rules.hosts["a.test"])
    local secured = built.services.s1
    assert.equal("partner", secured.client_certificate)
    assert.is_not_nil(secured.trust.authorities)
    assert.matches("^orders%.local|%x+$", secured.pool)

    -- A connection from before a revocation is not used again.
    document.format, document.services[1].revocations = 4, helpers.revoke(issuer)
    assert.not_equal(secured.pool, snapshot.build(document).services.s1.pool)
    document.services[1].revocations = nil

    document.client_authorities.default = "x"
    assert.matches("^authorities of the clients of workspace 'default'", select(2, snapshot.build(document)))
    document.client_authorities.default, document.format = authority, 3
    document.client_revocations = { default = "x" }
    assert.matches("^revocations of the clients of workspace 'default'", select(2, snapshot.build(document)))
    document.client_revocations = nil
    document.services[1].authorities = "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----"
    assert.matches("^authorities of service 'orders'", select(2, snapshot.build(document)))
  end)

  it("names the connections of the services that use TLS", function()
    for protocol, pool in pairs({ http = false, https = "orders.local", grpcs = "orders.local" }) do
      local built = snapshot.build({ format = 1, services = { service({ protocol = protocol }) } })
      assert.equal(pool or nil, built.services.s1.pool)
    end
  end)

  it("uses the targets of an upstream", function()
    local document = {
      format = 1, version = 1, services = { service({ upstream = "u1" }) }, routes = { route() },
      upstreams = { u1 = { targets = { { host = "10.0.0.1", port = 80, weight = 1 }, { host = "10.0.0.2", port = 80, weight = 1 } } } },
    }
    assert.equal(2, #snapshot.build(document).routes[1].service.targets)
    document.upstreams = nil
    assert.same({ nil, "service 'orders' uses an unknown upstream" }, { snapshot.build(document) })
  end)

  it("prepares how an upstream shares the requests", function()
    local targets = { { host = "10.0.0.1", port = 80, weight = 1 } }
    local built = snapshot.build({
      format = 1, services = { service({ upstream = "u1" }), service({ id = "s2", upstream = "u2" }) },
      upstreams = {
        u1 = { targets = targets, balancing = "least_requests", keep_sessions = true }, u2 = { targets = targets, balancing = "in_turn" },
      },
    }).services
    assert.is_true(built.s1.least_requests)
    assert.is_table(built.s1.session)
    assert.is_false(built.s2.least_requests)
    assert.is_nil(built.s2.session)
  end)

  it("prefers the timeouts and the retries of the route", function()
    local own = route({ connect_timeout = 10, write_timeout = 20, read_timeout = 30, retries = 0 })
    local built = snapshot.build({ format = 1, services = { service() }, routes = { own } }).routes[1]
    assert.equal(0.01, built.connect_timeout)
    assert.equal(0.02, built.write_timeout)
    assert.equal(0.03, built.read_timeout)
    assert.equal(0, built.retries)
  end)

  it("knows which part of a route is turned off", function()
    local cases = {
      { nil, nil, nil },
      { true, true, nil },
      { false, true, "route" },
      { true, false, "service" },
      { false, false, "route" },
    }
    for _, case in ipairs(cases) do
      local document = {
        format = 1, services = { service({ enabled = case[2] }) }, routes = { route({ enabled = case[1] }) },
      }
      assert.equal(case[3], snapshot.build(document).routes[1].disabled)
    end
  end)

  it("lists the upstreams to check", function()
    local function upstream(check)
      return { name = "u", targets = {}, health_check = check }
    end
    local built = snapshot.build({ format = 1, upstreams = { b = upstream({}), a = upstream({}), c = upstream() } })
    assert.equal(2, #built.checked_upstreams)
    assert.equal("a", built.checked_upstreams[1].id)
  end)

  it("checks targets that an authority of its own signed", function()
    local authority = helpers.certificate({ "ca.test" })
    local document = { format = 1, upstreams = { a = { name = "u", targets = {}, health_check = { authorities = authority } } } }
    assert.is_not_nil(snapshot.build(document).checked_upstreams[1].trust.authorities)
    document.upstreams.a.health_check.revocations = "x"
    local built, err = snapshot.build(document)
    assert.is_nil(built)
    assert.equal("revocations of the targets of upstream 'u': no list", err)
  end)

  it("knows which services have health checks", function()
    local built = snapshot.build({
      format = 1, services = { service({ upstream = "u1" }), service({ id = "s2" }) },
      upstreams = { u1 = { targets = {}, health_check = {} } },
    })
    assert.is_true(built.services.s1.checked)
    assert.is_false(built.services.s2.checked)
  end)

  it("knows which secrets each workspace needs", function()
    local secrets = function(config) return config.names end
    package.loaded["plugins.t-keys.handler"] = { name = "t-keys", version = "1", priority = 1, access = function() end, secrets = secrets }
    package.loaded["plugins.t-none.handler"] = { name = "t-none", version = "1", priority = 1, access = function() end }
    plugins.load({ "t-keys", "t-none" })
    local entry = {
      plugin = "t-keys", default = { id = "b1", config = { names = { "a" } } },
      consumers = { c1 = { id = "b2", config = { names = { "b", "c" } } } },
    }
    local built = snapshot.build({
      format = 1, services = { service() },
      routes = {
        route({ plugins = { entry, { plugin = "t-none", default = { id = "b3", config = {} } } } }),
        route({ id = "r2", workspace = "other", plugins = { { plugin = "t-keys", consumers = entry.consumers } } }),
      },
    })
    assert.same({ default = { a = true, b = true, c = true }, other = { b = true, c = true } }, built.secrets)
  end)

  it("reports dangling references and plugins", function()
    plugins.load({})
    local none = { { plugin = "none" } }
    local cases = {
      { { routes = { route({ service = "x" }) } }, "route 'orders' uses an unknown service" },
      { { services = { service() }, routes = { route({ plugins = none }) } },
        "route 'orders': plugin 'none' is not allowed on this node" },
      { { global_plugins = none }, "plugin 'none' is not allowed on this node" },
    }
    for _, case in ipairs(cases) do
      case[1].format = 1
      local built, err = snapshot.build(case[1])
      assert.is_nil(built)
      assert.equal(case[2], err)
    end
  end)
end)
