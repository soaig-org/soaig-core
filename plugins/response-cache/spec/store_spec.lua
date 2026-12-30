local store = require "plugins.response-cache.store"

describe("response-cache.store", function()
  local time

  before_each(function() time = 1000 end)
  after_each(helpers.reset)

  --- Starts a request, up to the phase access.
  local function open(options)
    options = options or {}
    options.now = function() return time end
    options.var = options.var or { http_host = "api.com" }
    local request = helpers.context(options)
    local entry = store.open(options.scope or "p1", options.client, function(query) return query end)
    store.watch(entry)
    return entry, request
  end

  --- Lets the service answer, in these chunks. Returns whether the answer can be kept.
  local function answer(entry, request, headers, chunks, max_bytes)
    local observer = (request.ctx.soaig.observers or {})[1]
    observer.head(request.status, headers)
    local kept = store.keep(entry, 60, max_bytes or 100)
    for i, chunk in ipairs(chunks) do
      observer.chunk(chunk, i == #chunks)
    end
    return kept
  end

  local function fill(options, headers, chunks)
    local entry, request = open(options)
    return answer(entry, request, headers or {}, chunks or { "body" })
  end

  --- Body kept for a request, or nil.
  local function kept(options)
    local found = store.find((open(options)))
    return found and found.body
  end

  it("keeps what the service answered", function()
    local entry, request = open()
    request.status = 301
    assert.is_true(answer(entry, request, {
      ["location"] = "/new", ["x-a"] = { "1", "2" }, ["content-length"] = "4", ["connection"] = "close", ["date"] = "now",
    }, { "bo", "dy" }))
    time = 1007.5

    local found = store.find((open()))
    assert.equal(301, found.status)
    assert.equal("body", found.body)
    assert.same({ location = "/new", ["x-a"] = { "1", "2" }, age = 7 }, found.headers)
  end)

  it("has nothing before the service answers", function()
    assert.is_nil(store.find((open())))
  end)

  it("adds its time to the one of another cache", function()
    fill({}, { age = "30" })
    time = 1005
    assert.equal(35, store.find((open())).headers.age)
  end)

  it("keeps apart what must not mix", function()
    fill({ client = { "ann" }, path = "/a", var = { http_host = "api.com", args = "x=1", soaig_client_scheme = "https" } })
    local function look(change)
      local options = { client = { "ann" }, path = "/a", var = { http_host = "api.com", args = "x=1", soaig_client_scheme = "https" } }
      change(options)
      return kept(options)
    end
    assert.equal("body", look(function() end))
    assert.is_nil(look(function(o) o.client = { "bob" } end))
    assert.is_nil(look(function(o) o.client = nil end))
    assert.is_nil(look(function(o) o.scope = "p2" end))
    assert.is_nil(look(function(o) o.path = "/b" end))
    assert.is_nil(look(function(o) o.var.args = "x=2" end))
    assert.is_nil(look(function(o) o.var.http_host = "api.com:81" end))
    assert.is_nil(look(function(o) o.var.soaig_client_scheme = "http" end))
  end)

  it("follows the header Vary", function()
    local french, english = { ["Accept-Language"] = "fr" }, { ["Accept-Language"] = "en" }
    fill({ headers = french }, { vary = "Accept-Language" }, { "bonjour" })
    assert.is_nil(kept({ headers = english }))
    assert.is_nil(kept())
    fill({ headers = english }, { vary = { "accept-language", "Accept" } }, { "hello" })
    fill({ headers = french }, { vary = "Accept, accept-language" }, { "bonjour" })
    assert.equal("bonjour", kept({ headers = french }))
    assert.equal("hello", kept({ headers = english }))
  end)

  it("remembers the headers that the client sent, not the ones that plugins add", function()
    local entry, request = open({ headers = { ["X-A"] = "1" } })
    request.req.set_header("X-A", "2")
    answer(entry, request, { vary = "X-A" }, { "body" })
    assert.equal("body", kept({ headers = { ["X-A"] = "1" } }))
    assert.is_nil(kept({ headers = { ["X-A"] = "2" } }))
  end)

  it("refuses an answer that depends on what it does not see", function()
    for _, vary in ipairs({ "*", "Accept, *", "X-Consumer-Name", "X-Forwarded-For", "X-Real-IP" }) do
      assert.is_false(fill({}, { vary = vary }))
    end
    assert.is_nil(kept())
  end)

  it("refuses a large body", function()
    assert.is_false(fill({}, { ["content-length"] = "101" }))
    assert.is_true(fill({}, {}, { ("x"):rep(60), ("x"):rep(60), "end" }))
    assert.is_nil(kept())
    fill({}, {}, { ("x"):rep(100), "" })
    assert.equal(100, #kept())
  end)

  it("refuses a body that was cut", function()
    fill({}, { ["content-length"] = "10" }, { "short" })
    assert.is_nil(kept())
    local entry, request = open()
    answer(entry, request, {}, {})
    request.ctx.soaig.observers[1].chunk("a", false)
    assert.is_nil(kept())
  end)

  it("counts the time that the service took", function()
    local entry, request = open()
    time = 1061
    answer(entry, request, {}, { "late" })
    assert.is_nil(kept())
  end)

  it("forgets an address for every client", function()
    fill({ client = { "ann" } })
    fill({ client = { "ann" }, path = "/other" })
    local slow, request = open({ client = { "ann" } })
    time = 1001
    store.forget((open({ client = { "bob" } })))
    assert.is_nil(kept({ client = { "ann" } }))
    assert.equal("body", kept({ client = { "ann" }, path = "/other" }))

    -- The service may have read this one before the change.
    answer(slow, request, {}, { "old" })
    assert.is_nil(kept({ client = { "ann" } }))
    time = 1002
    fill({ client = { "ann" } }, {}, { "new" })
    assert.equal("new", kept({ client = { "ann" } }))
  end)
end)
