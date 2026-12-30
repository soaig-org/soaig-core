describe("client_headers", function()
  local soaig = require "soaig"

  after_each(helpers.reset)

  it("gives what the client sent, whatever the plugins do", function()
    helpers.context({ var = { http_cookie = "a=1; session=2", http_authorization = "Bearer a" } })
    assert.equal("a=1; session=2", soaig.request.client_header("Cookie"))
    soaig.request.set_header("Cookie", "a=1")
    soaig.request.set_header("Accept-Encoding", "gzip")
    soaig.request.clear_header("authorization")
    -- As nginx does after these changes.
    ngx.var.http_cookie, ngx.var.http_accept_encoding, ngx.var.http_authorization = "a=1", "gzip", nil
    soaig.request.clear_header("Cookie")
    ngx.var.http_cookie = nil
    assert.equal("a=1; session=2", soaig.request.client_header("cookie"))
    assert.equal("Bearer a", soaig.request.client_header("Authorization"))
    assert.is_nil(soaig.request.client_header("Accept-Encoding"))
  end)

  it("remembers the encodings when a plugin keeps the answer", function()
    helpers.context({ var = { http_accept_encoding = "br" } })
    soaig.response.hold(function() end, 10)
    ngx.var.http_accept_encoding = nil
    assert.equal("br", soaig.request.client_header("Accept-Encoding"))
  end)

  it("does not remember the others", function()
    local request = helpers.context()
    soaig.request.set_header("X-A", "1")
    assert.is_nil(request.ctx.soaig.client_headers)
  end)
end)
