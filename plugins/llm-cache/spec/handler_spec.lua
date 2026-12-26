local metrics = require "soaig.metrics"
local plugin = require "plugins.llm-cache.handler"
local soaig = require "soaig"

describe("llm-cache", function()
  local conf, now

  before_each(function()
    now = 1000
    conf = { _id = "p1", ttl = 60, per_client = true, shared = false, max_bytes = 1000, generation = 1 }
  end)
  after_each(helpers.reset)

  --- Sends a call to the plugin.
  local function call(options)
    local sent = options.sent or '{"model":"m"}'
    options.method, options.body = "POST", sent
    options.var = { http_content_length = tostring(#sent), args = options.args }
    local request = helpers.context(options)
    request.time = function() return now end
    request.ctx.soaig.max_body_size = options.limit or 1000
    request.ctx.soaig.credential = options.credential
    if options.llm ~= false then
      soaig.llm.start({ operation = not options.free and "chat" or nil, request = options.request or {} })
    end
    plugin.access(conf)
    return request
  end

  --- Plays a whole call. The provider answers `options.answer`. Returns what the gateway
  -- gives to the client, the header of the cache and the request.
  local function ask(options)
    options = options or {}
    local request = call(options)
    local observer = (request.ctx.soaig.observers or {})[1]
    local body = request.exited and request.body() or options.answer or '{"id":"new"}'
    if observer then
      observer.head(options.gives_status or 200, options.gives or { ["content-type"] = "application/json" })
    end
    plugin.header_filter()
    if observer then
      observer.chunk(body:sub(1, 3), false)
      observer.chunk(body:sub(4), true)
    end
    plugin.log()
    return body, request.header["Cache-Status"], request
  end

  local OLD = { answer = '{"id":"old"}' }

  it("gives again the answer to the same request", function()
    local body, status, request = ask(OLD)
    assert.equal('{"id":"old"}', body)
    assert.equal("Soaig; fwd=miss; stored", status)
    assert.equal("miss", request.ctx.soaig.annotations.cache)
    assert.is_nil(soaig.llm.call().cached)

    now = now + 5
    body, status, request = ask()
    assert.equal('{"id":"old"}', body)
    assert.equal("Soaig; hit", status)
    assert.equal(5, request.header.age)
    assert.equal("application/json", request.header["content-type"])
    assert.is_true(soaig.llm.call().cached)
    assert.equal("hit", request.ctx.soaig.annotations.cache)
    metrics.flush()
    assert.matches('soaig_llm_cache_requests_total{workspace="default",route="orders",result="hit"} 1', metrics.render(), 1, true)
  end)

  it("keeps apart whatever may change the answer", function()
    local calls = {
      {}, { sent = '{"model": "m"}' }, { path = "/v1/messages" }, { args = "beta=true" },
      { consumer = { id = "c1" } }, { consumer = { id = "c2" } },
      { credential = { proof = "a" } }, { credential = { proof = "b" } },
      { headers = { ["Anthropic-Beta"] = "a" } }, { headers = { ["Anthropic-Beta"] = "a", ["OpenAI-Project"] = "p" } },
    }
    for round = 1, 2 do
      for i, options in ipairs(calls) do
        local copy = { answer = '{"id":' .. (round == 1 and i or 0) .. "}" }
        for name, value in pairs(options) do
          copy[name] = value
        end
        assert.equal('{"id":' .. i .. "}", (ask(copy)))
      end
    end
    conf.generation = 2
    assert.equal('{"id":"new"}', (ask()))
  end)

  it("knows a consumer again when its token is renewed", function()
    ask({ consumer = { id = "c1" }, credential = { proof = "a" }, answer = OLD.answer })
    assert.equal(OLD.answer, (ask({ consumer = { id = "c1" }, credential = { proof = "b" } })))
  end)

  it("shares the answers when it is told to", function()
    conf.per_client = false
    ask({ consumer = { id = "c1" }, answer = OLD.answer })
    assert.equal(OLD.answer, (ask({ consumer = { id = "c2" } })))
  end)

  it("asks the other gateways when it is told to", function()
    local get, set = soaig.cache.get, soaig.cache.set
    local seen = {}
    soaig.cache.get = function(_, shared) seen.get = shared end
    soaig.cache.set = function(_, _, ttl, shared) seen.set, seen.ttl = shared, ttl end
    conf.shared = true
    ask()
    soaig.cache.get, soaig.cache.set = get, set
    assert.same({ get = true, set = true, ttl = 60 }, seen)
  end)

  it("lets the client ask for a new answer", function()
    ask(OLD)
    local body, status = ask({ headers = { ["Cache-Control"] = "no-store" } })
    assert.equal('{"id":"new"}', body)
    assert.is_nil(status)
    assert.equal(OLD.answer, (ask()))
    body, status = ask({ headers = { ["Cache-Control"] = "No-Cache" }, answer = '{"id":"newer"}' })
    assert.equal('{"id":"newer"}', body)
    assert.equal("Soaig; fwd=request; stored", status)
    assert.equal('{"id":"newer"}', (ask()))
  end)

  it("leaves alone what it cannot repeat", function()
    for _, options in ipairs({ { free = true }, { llm = false }, { request = { conversation = "c" } }, { limit = 1 } }) do
      for _ = 1, 2 do
        local _, status = ask(options)
        assert.is_nil(status)
      end
    end
  end)

  it("only keeps whole answers", function()
    local EVENTS = { ["content-type"] = "text/event-stream" }
    for _, options in ipairs({
      { gives_status = 500 }, { gives = {} }, { gives = { ["content-type"] = "application/json", ["content-encoding"] = "br" } },
      { answer = '{"id":' }, { answer = '{"id":"' .. ("x"):rep(1000) .. '"}' },
      { gives = EVENTS, answer = "data: {}\n\n" },
    }) do
      ask(options)
      local _, status = ask()
      assert.equal("Soaig; fwd=miss; stored", status)
      helpers.reset()
    end
    ask({ gives = EVENTS, answer = "data: {}\n\ndata: [DONE]\n\n" })
    local body, _, request = ask()
    assert.equal("data: {}\n\ndata: [DONE]\n\n", body)
    assert.equal("text/event-stream", request.header["content-type"])
  end)
end)
