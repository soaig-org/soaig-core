local plugin = require "plugins.redirect.handler"

describe("redirect", function()
  after_each(helpers.reset)

  -- Asks for http://shop.test:80/a?b=1, unless the request says otherwise.
  local function location(conf, asked)
    asked = asked or {}
    local request = helpers.context({
      uri = "/a?b=1",
      var = { soaig_client_scheme = asked.scheme or "http", soaig_forwarded_port = asked.port or "80" },
    })
    ngx.ctx.soaig.host = "shop.test"
    conf.status = conf.status or 302
    plugin.access(conf)
    assert.equal(request.header.Location and conf.status, request.exited)
    return request.header.Location
  end

  it("keeps the path and the query", function()
    assert.equal("https://shop.test/a?b=1", location({ scheme = "https", status = 308 }))
    assert.equal("http://www.shop.test/a?b=1", location({ host = "www.shop.test" }))
  end)

  it("shows the port only when it is not the usual one", function()
    assert.equal("http://shop.test:8080/a?b=1", location({ port = 8080 }))
    assert.equal("https://shop.test:8443/a?b=1", location({ scheme = "https", port = 8443 }))
    assert.equal("https://shop.test/a?b=1", location({ scheme = "https" }, { port = "8000" }))
    assert.equal("http://a.test:8000/a?b=1", location({ host = "a.test" }, { port = "8000" }))
  end)

  it("lets a request that is already there go on", function()
    assert.is_nil(location({ scheme = "https" }, { scheme = "https", port = "443" }))
    assert.is_nil(location({ scheme = "https" }, { scheme = "https", port = "8443" }))
    assert.is_nil(location({ host = "shop.test", port = 80 }))
  end)
end)
