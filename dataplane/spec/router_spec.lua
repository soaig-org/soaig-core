local router = require "soaig.router"

local function route(name, options)
  options.name = name
  return options
end

local function find(routes, host, path, method, headers, scheme)
  local found, length = router.new(routes):match(host, path, method or "GET", function(name)
    return (headers or {})[name]
  end, function() return scheme end)
  return found and found.name, length
end

describe("router", function()
  it("returns nothing without routes", function()
    assert.is_nil(find({}, "a.com", "/"))
    assert.is_nil(find({}, nil, "/"))
  end)

  it("matches prefixes on segment boundaries", function()
    local routes = { route("orders", { paths = { "/orders" } }) }
    assert.equal("orders", find(routes, "a.com", "/orders"))
    assert.equal("orders", find(routes, "a.com", "/orders/"))
    assert.equal("orders", find(routes, "a.com", "/orders/1/lines"))
    assert.is_nil(find(routes, "a.com", "/orders-old"))
    assert.is_nil(find(routes, "a.com", "/order"))
    assert.is_nil(find(routes, "a.com", "/"))
  end)

  it("gives the length of the prefix", function()
    local routes = { route("a", { paths = { "/v1/orders/" } }), route("root", { hosts = { "b.com" } }) }
    assert.same({ "a", 10 }, { find(routes, "a.com", "/v1/orders/1") })
    assert.same({ "root", 0 }, { find(routes, "b.com", "/x") })
  end)

  it("prefers the longest path", function()
    local routes = {
      route("root", { paths = { "/" } }),
      route("short", { paths = { "/v1" } }),
      route("long", { paths = { "/v1/orders" } }),
    }
    assert.equal("long", find(routes, "a", "/v1/orders/2"))
    assert.equal("short", find(routes, "a", "/v1/other/2"))
    assert.equal("root", find(routes, "a", "/v2"))
  end)

  it("matches an exact path alone, before any prefix", function()
    local routes = {
      route("prefix", { paths = { "/orders" }, priority = 9 }),
      route("exact", { paths = { "/orders", "/slash/" }, path_type = "exact", methods = { "GET" } }),
      route("strong", { paths = { "/orders" }, path_type = "exact", methods = { "PUT" }, priority = 1 }),
    }
    assert.same({ "exact", 7 }, { find(routes, "a.com", "/orders") })
    assert.equal("strong", find(routes, "a.com", "/orders", "PUT"))
    assert.equal("prefix", find(routes, "a.com", "/orders", "POST"))
    assert.equal("prefix", find(routes, "a.com", "/orders/"))
    assert.equal("prefix", find(routes, "a.com", "/orders/1"))
    assert.equal("exact", find(routes, "a.com", "/slash/"))
    assert.is_nil(find(routes, "a.com", "/slash"))
    assert.is_nil(find(routes, "a.com", "/slash/1"))
  end)

  it("falls back to a shorter path when the method does not match", function()
    local routes = {
      route("read", { paths = { "/a" } }),
      route("write", { paths = { "/a/b" }, methods = { "POST" } }),
    }
    assert.equal("write", find(routes, "h", "/a/b", "POST"))
    assert.equal("read", find(routes, "h", "/a/b", "GET"))
  end)

  it("tells HTTP from HTTPS", function()
    local routes = {
      route("both", { paths = { "/a" }, schemes = { "http", "https" } }),
      route("clear", { paths = { "/a", "/b" }, schemes = { "http" } }),
    }
    for _, scheme in ipairs({ "http", "https" }) do
      assert.equal(scheme == "http" and "clear" or "both", find(routes, "h", "/a", "GET", nil, scheme))
    end
    assert.equal("clear", find(routes, "h", "/b", "GET", nil, "http"))
    assert.is_nil(find(routes, "h", "/b", "GET", nil, "https"))
  end)

  it("prefers exact hosts, then the longest wildcard, then no host", function()
    local routes = {
      route("any", { paths = { "/a" } }),
      route("wide", { hosts = { "*.example.com" } }),
      route("narrow", { hosts = { "*.eu.example.com" } }),
      route("exact", { hosts = { "API.eu.example.com" } }),
    }
    assert.equal("exact", find(routes, "api.eu.example.com", "/a"))
    assert.equal("narrow", find(routes, "x.eu.example.com", "/a"))
    assert.equal("wide", find(routes, "x.y.example.com", "/a"))
    assert.equal("any", find(routes, "example.com", "/a"))
    assert.is_nil(find(routes, "example.com", "/b"))
  end)

  it("requires every header condition", function()
    local routes = {
      route("plain", { paths = { "/" } }),
      route("one", { paths = { "/" }, headers = { ["X-Version"] = { "2", "3" } } }),
      route("two", { paths = { "/" }, headers = { ["X-Version"] = { "2" }, ["X-Beta"] = { "yes" } } }),
    }
    assert.equal("plain", find(routes, "h", "/"))
    assert.equal("one", find(routes, "h", "/", "GET", { ["x-version"] = "3" }))
    assert.equal("two", find(routes, "h", "/", "GET", { ["x-version"] = "2", ["x-beta"] = "yes" }))
    assert.equal("plain", find(routes, "h", "/", "GET", { ["x-version"] = "1" }))
  end)

  it("orders equal paths by priority, method, then name", function()
    local a = route("a", { paths = { "/" } })
    local b = route("b", { paths = { "/" } })
    local with_method = route("z", { paths = { "/" }, methods = { "GET" } })
    local important = route("zz", { paths = { "/" }, priority = 5 })
    assert.equal("a", find({ b, a }, "h", "/"))
    assert.equal("z", find({ a, with_method, b }, "h", "/"))
    assert.equal("zz", find({ a, with_method, important }, "h", "/"))
  end)

  it("handles paths deeper than any route", function()
    assert.equal("a", find({ route("a", { paths = { "/a" } }) }, "h", "/a/" .. ("b/"):rep(500)))
  end)
end)
