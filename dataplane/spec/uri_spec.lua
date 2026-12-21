local uri = require "soaig.uri"

describe("uri.normalize", function()
  local cases = {
    { "/orders", "/orders", "leaves a plain path alone" },
    { "/orders?x=/../a", "/orders", "drops the query" },
    { "/orders#x", "/orders", "drops the fragment" },
    { "/a//b///c", "/a/b/c", "merges slashes" },
    { "/a/./b/../c", "/a/c", "resolves dot segments" },
    { "/../../etc", "/etc", "never goes above the root" },
    { "/a/..", "/", "resolves to the root" },
    { "/a/b/..", "/a/", "keeps the slash of a folder" },
    { "/a/b/.", "/a/b/", "treats a final dot as a folder" },
    { "/a//", "/a/", "keeps a final slash" },
    { "/%61dmin", "/admin", "decodes unreserved characters" },
    { "/a/%2e%2e/admin", "/admin", "decodes dots before resolving them" },
    { "/a%2fb", "/a%2Fb", "keeps an encoded slash" },
    { "/a%zz", "/a%zz", "keeps an invalid escape" },
    { "http://example.com/a?b", "/a", "accepts an absolute URI" },
    { "http://example.com", "/", "accepts an absolute URI without path" },
    { "http://example.com?a=b", "/", "accepts an absolute URI with only a query" },
    { "*", "/", "maps the asterisk form to the root" },
    { "/.well-known/a", "/.well-known/a", "keeps names that start with a dot" },
  }
  for _, case in ipairs(cases) do
    it(case[3], function()
      assert.equal(case[2], uri.normalize(case[1]))
    end)
  end

  it("is idempotent", function()
    for _, case in ipairs(cases) do
      assert.equal(case[2], uri.normalize(uri.normalize(case[1])))
    end
  end)
end)

describe("uri.join", function()
  for _, case in ipairs({
    { "/", "", "/" }, { "/", "/a", "/a" }, { "/", "a", "/a" }, { "", "/a", "/a" },
    { "/v1", "", "/v1" }, { "/v1", "/a", "/v1/a" }, { "/v1/", "/a", "/v1/a" }, { "/v1/", "a", "/v1/a" },
  }) do
    it(("joins %q and %q"):format(case[1], case[2]), function()
      assert.equal(case[3], uri.join(case[1], case[2]))
    end)
  end
end)
