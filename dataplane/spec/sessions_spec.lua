local dns = require "soaig.dns"

describe("sessions", function()
  local sessions, addresses, real_addresses, real_resolve

  before_each(function()
    addresses = { a = { "1.1.1.1" }, b = { "2.2.2.1", "2.2.2.2" } }
    real_addresses, real_resolve = dns.addresses, dns.resolve
    dns.addresses = function(host) return addresses[host] end
    dns.resolve = function(host) return addresses[host] and addresses[host][1] end
    sessions = helpers.fresh("soaig.sessions")
  end)

  after_each(function()
    dns.addresses, dns.resolve = real_addresses, real_resolve
    helpers.reset()
  end)

  local function service(id)
    local a, b = { host = "a", port = 80 }, { host = "b", port = 80 }
    return { targets = { a, b }, session = sessions.compile(id or "u1", { a, b }) }, a, b
  end

  --- What a client sends back after an answer of this target.
  local function cookie_of(to, target, address, scheme)
    return sessions.cookie({ service = to, target = target, address = address }, scheme)
  end

  local function request(to, cookie)
    helpers.request({ var = { http_cookie = cookie } })
    return { service = to }
  end

  it("finds the server and the address where the session began", function()
    local to, a, b = service()
    for _, expected in ipairs({ { a, "1.1.1.1" }, { b, "2.2.2.1" }, { b, "2.2.2.2" } }) do
      local cookie = cookie_of(to, expected[1], expected[2]):match("^[^;]+")
      assert.same(expected, { sessions.find(request(to, "x=1; " .. cookie .. "; y=2")) })
    end
  end)

  it("finds the same server on another gateway", function()
    local first, a = service()
    local cookie = cookie_of(first, a, "1.1.1.1")
    local second, same = service()
    assert.equal(same, (sessions.find(request(second, cookie))))
  end)

  it("gives the cookie once", function()
    local to, a = service()
    local ctx = request(to, cookie_of(to, a, "1.1.1.1"))
    ctx.target, ctx.address = sessions.find(ctx)
    assert.is_nil(sessions.cookie(ctx, "http"))
    ctx.target, ctx.address = to.targets[2], "2.2.2.1"
    assert.is_string(sessions.cookie(ctx, "http"))
  end)

  it("hides the cookie from scripts, and from HTTP when the client uses HTTPS", function()
    local to, a = service()
    assert.matches("^soaig_server_%x+=%x+; Path=/; HttpOnly; SameSite=Lax$", cookie_of(to, a, "1.1.1.1", "http"))
    assert.matches("; Secure$", cookie_of(to, a, "1.1.1.1", "https"))
  end)

  it("names a cookie for each upstream", function()
    local one, two = service("u1"), service("u2")
    assert.not_equal(one.session.cookie, two.session.cookie)
  end)

  it("begins a session without a cookie that it knows", function()
    local to = service()
    assert.is_nil(sessions.find(request({ targets = {} }, "x=1")))
    assert.is_nil(sessions.find(request(to, nil)))
    assert.is_nil(sessions.find(request(to, to.session.cookie .. "=abc")))
  end)

  it("leaves a server that fails its checks, unless they all do", function()
    local to, a, b = service()
    local cookie = cookie_of(to, a, "1.1.1.1")
    a.down = true
    assert.is_nil(sessions.find(request(to, cookie)))
    b.down = true
    assert.equal(a, (sessions.find(request(to, cookie))))
  end)

  it("follows a server that changes its address", function()
    local to, a = service()
    local cookie = cookie_of(to, a, "1.1.1.1")
    addresses.a = { "1.1.1.9" }
    assert.same({ a, "1.1.1.9" }, { sessions.find(request(to, cookie)) })
    addresses.a = nil
    assert.is_nil(sessions.find(request(to, cookie)))
  end)
end)
