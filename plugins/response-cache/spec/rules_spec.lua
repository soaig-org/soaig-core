local rules = require "plugins.response-cache.rules"

describe("response-cache.rules", function()
  after_each(helpers.reset)

  --- Tells whether a rule with these conditions is for the request.
  local function matches(request, ...)
    helpers.context(request)
    return rules.compile({ { name = "rule", conditions = { ... } } })() ~= nil
  end

  local function path_is(path, operator, ...)
    return matches({ path = path }, { field = "REQUEST_FILENAME", operator = operator, values = { ... } })
  end

  it("compares the path", function()
    assert.is_true(path_is("/a/b", "equals", "/x", "/a/b"))
    assert.is_false(path_is("/a/b", "equals", "/a"))
    assert.is_false(path_is("/A", "equals", "/a"))
    assert.is_true(path_is("/a/b", "starts_with", "/a"))
    assert.is_false(path_is("/b/a", "starts_with", "/a"))
    assert.is_true(path_is("/a.css", "ends_with", ".css"))
    assert.is_false(path_is("/a.css/b", "ends_with", ".css"))
    assert.is_true(path_is("/a/%.b/c", "contains", "/%.b/"))
    assert.is_false(path_is("/a/xb/c", "contains", "/.b/"))
    assert.is_true(path_is("/my%20file+1", "equals", "/my file+1"))
  end)

  it("understands * as any text", function()
    for pattern, wanted in pairs({
      ["*"] = true, ["/products/*/image"] = true, ["/products/*"] = true, ["*/image"] = true, ["/p*/42/*e"] = true,
      ["/products/42/image"] = true, ["/products/42/image*"] = true, ["/products**/image"] = true,
      ["/products/*/images"] = false, ["/product/*"] = false, ["/products/42"] = false, ["*/43/*"] = false,
      ["/products/42/im*mage"] = false, ["*image*image"] = false, ["/products/.*"] = false,
    }) do
      assert.equal(wanted, path_is("/products/42/image", "wildcard", pattern), pattern)
    end
  end)

  it("reads the parameters", function()
    local request = { args = { page = "2", tag = { "a", "b" }, debug = true } }
    local function has(field, operator, value)
      return matches(request, { field = field, operator = operator, values = { value } })
    end
    assert.is_true(has("ARGS:page", "equals", "2"))
    assert.is_true(has("ARGS:tag", "equals", "b"))
    assert.is_false(has("ARGS:tag", "equals", "c"))
    assert.is_true(has("ARGS:debug", "wildcard", "*"))
    assert.is_false(has("ARGS:other", "wildcard", "*"))
    assert.is_true(has("ARGS:p*", "equals", "2"))
    assert.is_true(has("ARGS", "equals", "a"))
    assert.is_false(matches({}, { field = "ARGS", operator = "wildcard", values = { "*" } }))
  end)

  it("reads the headers and the cookies", function()
    local request = { headers = { ["X-Tenant"] = "a", Cookie = "theme=dark; session=a=b ;theme=light" } }
    local function has(field, value)
      return matches(request, { field = field, operator = "equals", values = { value } })
    end
    assert.is_true(has("REQUEST_HEADERS:X-Tenant", "a"))
    assert.is_true(has("REQUEST_HEADERS:x-tenant", "a"))
    assert.is_true(has("REQUEST_COOKIES:session", "a=b"))
    assert.is_true(has("REQUEST_COOKIES:theme", "light"))
    assert.is_false(has("REQUEST_COOKIES:Theme", "light"))
    request.headers.Cookie = { "a=1", "b=2" }
    assert.is_true(has("REQUEST_COOKIES:b", "2"))
    request.headers.Cookie = nil
    assert.is_false(has("REQUEST_COOKIES", "2"))
  end)

  it("reverses a condition, also for an absent field", function()
    local function without(field, value)
      return matches({ args = { a = "1" } }, { field = field, operator = "equals", values = { value }, ["not"] = true })
    end
    assert.is_false(without("ARGS:a", "1"))
    assert.is_true(without("ARGS:a", "2"))
    assert.is_true(without("ARGS:b", "1"))
  end)

  it("asks for all the conditions, and gives the first rule", function()
    local function first(path, x)
      helpers.context({ path = path, args = { x = x } })
      local rule = rules.compile({
        { name = "both", conditions = {
          { field = "REQUEST_FILENAME", operator = "equals", values = { "/a" } },
          { field = "ARGS:x", operator = "equals", values = { "1" } },
        } },
        { name = "path", conditions = { { field = "REQUEST_FILENAME", operator = "equals", values = { "/a" } } } },
      })()
      return rule and rule.name
    end
    assert.equal("both", first("/a", "1"))
    assert.equal("path", first("/a", "2"))
    assert.is_nil(first("/b", "1"))
    assert.is_true(matches({}))
  end)

  it("removes parameters from a query", function()
    local filter = rules.query_filter({ "utm_*", "fbclid" })
    assert.equal("b=2&a=%201&c", filter("utm_source=x&b=2&fbclid=1&a=%201&utm%5Fid=3&c"))
    assert.equal("", filter("fbclid"))
    assert.equal("FBCLID=1", filter("FBCLID=1"))
    assert.equal("a=1&&b", rules.query_filter({})("a=1&&b"))
  end)
end)
