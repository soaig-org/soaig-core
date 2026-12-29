local cjson = require "cjson.safe"
local plugin = require "plugins.llm-proxy.handler"
local soaig = require "soaig"
local usage = require "plugins.llm-proxy.usage"

describe("llm-proxy", function()
  local time, real_get

  before_each(function()
    time, real_get = 100, soaig.secrets.get
    soaig.secrets.get = function(name) return name == "provider" and "real-key" or nil end
  end)
  after_each(function()
    soaig.secrets.get = real_get
    helpers.reset()
  end)

  local function prepare(options)
    options = options or {}
    return plugin.prepare({
      format = options.format or "openai", secret = options.secret or "provider", aliases = options.aliases or {},
      models = options.models or {}, stream_usage = options.stream_usage ~= false, fallbacks = options.fallbacks,
    })
  end

  local function call(conf, body, options)
    options = options or {}
    options.method = options.method or "POST"
    options.path = options.path or "/v1/chat/completions"
    options.body = type(body) == "table" and cjson.encode(body) or body
    options.var = { http_content_length = tostring(options.size or #(options.body or "")) }
    options.now = function() return time end
    local request = helpers.context(options)
    request.ctx.soaig.max_body_size = 1000000
    plugin.access(conf)
    request.sent = ngx.req.get_body_data()
    return request
  end

  --- Sends the parts of an answer through the plugin. Returns what the client gets.
  local function answer(request, kind, parts)
    request.resp.get_headers = function() return { ["content-type"] = kind } end
    request.header["Content-Length"] = 5
    plugin.header_filter()
    local shown = {}
    for i, part in ipairs(parts) do
      request.arg[1], request.arg[2] = part, i == #parts
      plugin.body_filter()
      shown[i] = request.arg[1]
    end
    return table.concat(shown), shown
  end

  local function code(request)
    return request.exited, cjson.decode(request.body()).error.code
  end

  local CHAT = { model = "m", messages = { { role = "user", content = "hello" } } }

  it("presents the key of the gateway, and hides the client", function()
    local headers = { Authorization = "Bearer mine", ["X-API-Key"] = "mine", Cookie = "mine", ["Accept-Encoding"] = "gzip", ["X-A"] = "1" }
    local request = call(prepare(), CHAT, { headers = headers })
    assert.is_nil(request.exited)
    assert.same({ Authorization = "Bearer real-key", ["X-A"] = "1" }, request.request_headers)
    assert.equal("1", request.var.soaig_hide_client)
    assert.equal("chat", soaig.llm.call().operation)

    request = call(prepare({ format = "anthropic" }), CHAT, { path = "/v1/messages", headers = { Authorization = "Bearer mine" } })
    assert.same({ ["X-API-Key"] = "real-key" }, request.request_headers)
    assert.equal("messages", soaig.llm.call().operation)
  end)

  describe("with other providers", function()
    local real_fall_back, replacements

    before_each(function()
      real_fall_back, replacements = soaig.request.fall_back, nil
      soaig.request.fall_back = function(list) replacements = list end
      soaig.secrets.get = function(name) return name ~= "none" and "key-of-" .. name or nil end
    end)
    after_each(function() soaig.request.fall_back = real_fall_back end)

    local function provider(service, options)
      options = options or {}
      return { service = service, secret = options.secret, models = options.models or {}, stream_usage = options.stream_usage ~= false }
    end

    local function names()
      local list = {}
      for i, replacement in ipairs(replacements or {}) do
        list[i] = replacement.service
      end
      return list
    end

    it("changes the key and the model for each of them", function()
      local conf = prepare({ aliases = { fast = "small-1" }, fallbacks = {
        provider("second", { secret = "other", models = { fast = "tiny-2" }, stream_usage = false }),
        provider("third", { models = { ["small-1"] = "tiny-3" } }),
        provider("fourth"),
      } })
      local request = call(conf, '{"model":"fast","stream":true}')
      assert.same({ "second", "third", "fourth" }, names())
      assert.equal("small-1", soaig.llm.call().model)

      replacements[1].change()
      assert.equal('{"model":"tiny-2","stream":true}', ngx.req.get_body_data())
      assert.same({ Authorization = "Bearer key-of-other" }, request.request_headers)
      assert.equal("tiny-2", soaig.llm.call().model)
      assert.is_false(soaig.llm.call().hide_usage)

      replacements[2].change()
      assert.equal('{"stream_options":{"include_usage":true},"model":"tiny-3","stream":true}', ngx.req.get_body_data())
      assert.same({}, request.request_headers)
      assert.is_true(soaig.llm.call().hide_usage)

      replacements[3].change()
      assert.equal("small-1", soaig.llm.call().model)
    end)

    it("leaves out the ones that cannot take the call", function()
      local request = call(prepare({ fallbacks = {
        provider("second", { models = { other = "x" } }), provider("third", { secret = "none" }), provider("fourth"),
      } }), CHAT)
      assert.same({ "fourth" }, names())
      assert.matches("no secret named none", request.logs[1].message)
      replacements = nil
      call(prepare({ fallbacks = { provider("second", { models = { other = "x" } }) } }), CHAT)
      assert.is_nil(replacements)
    end)

    it("never mixes the vectors of two models", function()
      call(prepare({ fallbacks = { provider("second", { models = { m = "x" } }), provider("third") } }), { model = "m", input = "a" },
        { path = "/v1/embeddings" })
      assert.same({ "third" }, names())
    end)

    it("stays with the provider that holds the conversation", function()
      local conf = prepare({ fallbacks = { provider("second") } })
      for _, field in ipairs({ "previous_response_id", "conversation" }) do
        call(conf, { model = "m", input = "a", [field] = "1" }, { path = "/v1/responses" })
        assert.is_nil(replacements)
      end
      call(conf, '{"model":"m","previous_response_id":null}', { path = "/v1/responses" })
      assert.same({ "second" }, names())
    end)

    it("does not try elsewhere what consumes no token, or was refused", function()
      local conf = prepare({ models = { "m" }, fallbacks = { provider("second") } })
      call(conf, CHAT, { path = "/v1/responses/input_tokens" })
      call(conf, nil, { path = "/v1/models", method = "GET" })
      assert.equal(403, call(conf, { model = "other" }).exited)
      assert.is_nil(replacements)
    end)
  end)

  describe("with paths of its own", function()
    local real_fall_back, replacements

    before_each(function()
      real_fall_back, replacements = soaig.request.fall_back, nil
      soaig.request.fall_back = function(list) replacements = list end
      soaig.secrets.get = function(name) return name ~= "none" and "key-of-" .. name or nil end
    end)
    after_each(function() soaig.request.fall_back = real_fall_back end)

    local disabled
    before_each(function() disabled = {} end)

    --- Sends a call under /llm. Returns the request, the service and its path.
    local function ask(items, body, options)
      options = options or {}
      options.path = "/llm" .. (options.path or "/chat/completions")
      options.prefix_length, options.strip_path = 4, true
      options.services = {}
      for _, item in ipairs(items) do
        options.services[item.provider] = { name = item.provider, disabled = disabled[item.provider] }
      end
      local request = call(plugin.prepare({ providers = items }), body, options)
      local ctx = request.ctx.soaig
      return request, ctx.service.name, ctx.path:sub(5)
    end

    local function others()
      local list = {}
      for i, replacement in ipairs(replacements or {}) do
        list[i] = replacement.service
      end
      return list
    end

    it("finds the format, the address and the key", function()
      local openai, anthropic = { provider = "openai" }, { provider = "anthropic", secret = "mine" }
      for _, path in ipairs({ "/chat/completions", "/v1/chat/completions" }) do
        local request, service, sent = ask({ openai }, CHAT, { path = path, headers = { Authorization = "Bearer mine" } })
        assert.same({ "openai", "/chat/completions" }, { service, sent })
        assert.same({ Authorization = "Bearer key-of-openai" }, request.request_headers)
      end
      local request, service, sent = ask({ openai, anthropic }, CHAT, { path = "/v1/messages" })
      assert.same({ "anthropic", "/messages" }, { service, sent })
      assert.same({ ["X-API-Key"] = "key-of-mine" }, request.request_headers)
      assert.equal("anthropic", soaig.llm.call().format)
      assert.is_nil(replacements)
    end)

    it("follows the order of the providers that have the model", function()
      local items = {
        { provider = "openai", models = { fast = "gpt-small", big = "gpt-big" } },
        { provider = "mistral", models = { fast = "mistral-small", other = "mistral-other" } },
        { provider = "ollama", models = { fast = "llama" } },
      }
      local request, service = ask(items, '{"model":"fast","stream":true}')
      assert.equal("openai", service)
      assert.equal('{"stream_options":{"include_usage":true},"model":"gpt-small","stream":true}', request.sent)
      assert.same({ "mistral", "ollama" }, others())
      replacements[1].change()
      assert.equal('{"model":"mistral-small","stream":true}', ngx.req.get_body_data())
      assert.same({ Authorization = "Bearer key-of-mistral" }, request.request_headers)
      replacements[2].change()
      assert.same({}, request.request_headers)

      replacements = nil
      assert.equal("mistral", select(2, ask(items, { model = "other" })))
      assert.is_nil(replacements)
      assert.same({ 403, "model_not_allowed" }, { code((ask(items, { model = "gpt-small" }))) })
    end)

    it("leaves out a provider without key, or turned off", function()
      local items = { { provider = "openai", secret = "none", models = { m = "a" } }, { provider = "mine", models = { m = "b" } } }
      local request, service = ask(items, CHAT)
      assert.equal("mine", service)
      assert.matches("no secret named none", request.logs[1].message)
      disabled.mine = true
      assert.same({ 503, "service_disabled" }, { code((ask(items, CHAT))) })
      assert.same({ 503, "provider_key_missing" }, { code((ask({ items[1] }, CHAT))) })
    end)

    it("refuses what no provider serves", function()
      local function refusal(provider, path, method)
        return { code((ask({ { provider = provider } }, CHAT, { path = path, method = method }))) }
      end
      assert.same({ 404, "unknown_endpoint" }, refusal("mistral", "/responses"))
      assert.same({ 404, "unknown_endpoint" }, refusal("openai", "/v1/messages"))
      assert.same({ 404, "unknown_endpoint" }, refusal("openai", "/v1/files"))
      assert.same({ 404, "unknown_endpoint" }, refusal("openai", "/files/chat/completions"))
      assert.same({ 404, "unknown_endpoint" }, refusal("openai", "/chat/completions", "DELETE"))
    end)

    it("lists the models that clients may ask for", function()
      local items = { { provider = "openai", models = { b = "x", a = "y" } }, { provider = "mistral", models = { b = "z" } } }
      local document = cjson.decode(ask(items, nil, { path = "/v1/models", method = "GET" }).body())
      assert.same({ "a", "b" }, { document.data[1].id, document.data[2].id })
      assert.is_nil(document.data[3])

      local list = { path = "/v1/models", method = "GET" }
      assert.is_nil((ask({ { provider = "openai" } }, nil, list)).exited)
      list = { path = "/v1/models", method = "GET", headers = { ["anthropic-version"] = "2023-06-01" } }
      local request = ask({ { provider = "anthropic" } }, nil, list)
      assert.equal("key-of-anthropic", request.request_headers["X-API-Key"])
    end)

    it("leaves the budget to token-budget", function()
      assert.is_nil((ask({ { provider = "openai" } }, nil, { path = "/token-budget", method = "GET" })).exited)
      assert.is_true(soaig.llm.call().asks_budget)
    end)

    it("knows the providers of its manifest", function()
      local manifest = assert(io.open("plugins/llm-proxy/plugin.yaml")):read("*a")
      local providers = require "plugins.llm-proxy.providers"
      local count = 0
      for name in manifest:match("\nservices:\n(.-)\nguard:"):gmatch("\n?  (%l+): {") do
        assert.is_table(providers.KNOWN[name])
        count = count + 1
      end
      for _ in pairs(providers.KNOWN) do
        count = count - 1
      end
      assert.equal(0, count)
    end)
  end)

  it("tells which secrets it needs", function()
    local conf = prepare({ fallbacks = { { service = "a", models = {} }, { service = "b", secret = "other", models = {} } } })
    assert.same({ "provider", "other" }, plugin.secrets(conf))
  end)

  it("works without a key, for a service that has none", function()
    local conf = plugin.prepare({ format = "openai", aliases = {}, models = {}, stream_usage = true })
    assert.same({}, call(conf, CHAT, { headers = { Authorization = "Bearer mine" } }).request_headers)
  end)

  it("says when the gateway misses the key", function()
    local request = call(prepare({ secret = "none" }), CHAT)
    assert.same({ 503, "provider_key_missing" }, { code(request) })
    assert.matches("no secret named none", request.logs[1].message)
  end)

  it("only serves the addresses whose tokens it can count", function()
    local function served(path, method, format)
      return not call(prepare({ format = format }), CHAT, { path = path, method = method }).exited
    end
    for _, path in ipairs({ "/v1/chat/completions", "/responses", "/v1/responses/compact", "/v1/responses/input_tokens", "/v1/embeddings" }) do
      assert.is_true(served(path))
    end
    assert.is_true(served("/v1/models", "GET"))
    assert.is_true(served("/v1/models/gpt-5", "GET"))
    assert.is_nil(soaig.llm.call().operation)
    assert.is_false(soaig.llm.call().asks_budget)
    assert.is_true(served("/v1/token-budget", "GET"))
    assert.is_nil(soaig.llm.call().operation)
    assert.is_true(soaig.llm.call().asks_budget)
    assert.is_false(served("/v1/token-budget"))
    assert.is_true(served("/v1/messages/count_tokens", "POST", "anthropic"))
    assert.is_nil(soaig.llm.call().operation)
    for _, path in ipairs({ "/v1/batches", "/v1/files", "/v1/completions", "/v1/messages", "/", "/%2e%2e%2ffiles/v1/chat/completions" }) do
      assert.is_false(served(path))
    end
    assert.is_false(served("/v1/responses/resp_1", "GET"))
    assert.is_false(served("/v1/models/..%2ffiles", "GET"))
    assert.is_false(served("/v1/models/m", "DELETE"))
    assert.is_false(served("/v1/messages/batches", "POST", "anthropic"))
  end)

  it("refuses a body that it cannot read", function()
    for _, body in ipairs({ "", "nope", "[]", "3", '{"model":3}', '{"messages":[]}' }) do
      assert.same({ 400, "bad_request" }, { code(call(prepare(), body)) })
    end
    assert.same({ 413, "request_too_large" }, { code(call(prepare(), CHAT, { size = 1000001 })) })
    local background = call(prepare(), { model = "m", background = true }, { path = "/v1/responses" })
    assert.same({ 400, "background_not_supported" }, { code(background) })
  end)

  it("replaces an alias", function()
    local conf = prepare({ aliases = { fast = "gpt-small" } })
    local request = call(conf, '{"tools":[],"model":"fast","messages":[]}')
    assert.equal('{"tools":[],"model":"gpt-small","messages":[]}', request.sent)
    assert.equal("gpt-small", soaig.llm.call().model)
    assert.equal('{"model":"other"}', call(conf, '{"model":"other"}').sent)
  end)

  it("only lets the allowed models pass", function()
    local conf = prepare({ aliases = { fast = "small" }, models = { "small" } })
    assert.is_nil(call(conf, { model = "fast" }).exited)
    assert.is_nil(call(conf, { model = "small" }).exited)
    assert.same({ 403, "model_not_allowed" }, { code(call(conf, { model = "large" })) })
    assert.is_nil(soaig.llm.call())
    assert.same({ 400, "bad_request" }, { code(call(conf, '{"model":"large","model":"small"}')) })
  end)

  it("refuses a field that some providers would read under another spelling", function()
    local conf = prepare({ models = { "small" } })
    for _, field in ipairs({ '"Model":"big"', '"BACKGROUND":true', '"max_to\226\132\170ens":9', '"\197\191tream":true',
      '"stream_options":{"include_usage":true,"Include_usage":false}' }) do
      assert.same({ 400, "bad_request" }, { code(call(conf, '{"model":"small",' .. field .. "}")) })
    end
    assert.is_nil(call(conf, '{"model":"small","myOption":1}').exited)
  end)

  it("refuses a field that is there twice, because providers do not all read the same one", function()
    for _, field in ipairs({ '"model":"b"', '"stream":true,"stream":null', '"stream_options":["a"]',
      '"stream_options":{"include_usage":true,"include_usage":null}' }) do
      assert.same({ 400, "bad_request" }, { code(call(prepare(), '{"model":"a",' .. field .. "}")) })
    end
  end)

  it("reads the values that some providers take for true", function()
    assert.same({ 400, "background_not_supported" }, { code(call(prepare(), '{"model":"a","background":1}')) })
    assert.is_nil(call(prepare(), '{"model":"a","background":null,"stream":null}').exited)
    assert.is_true(cjson.decode(call(prepare(), '{"model":"a","stream":"true"}').sent).stream_options.include_usage)
  end)

  it("ignores a consumption that is not a number of tokens", function()
    local request = call(prepare(), CHAT)
    answer(request, "application/json", { '{"usage":{"prompt_tokens":-5,"completion_tokens":NaN}}' })
    assert.same({ input = 0, cached_input = 0, cache_write = 0, output = 0 }, soaig.llm.call().usage)
    answer(request, "application/json", { '{"usage":{"prompt_tokens":1e999,"completion_tokens":7}}' })
    assert.same({ input = 0, cached_input = 0, cache_write = 0, output = 7 }, soaig.llm.call().usage)
  end)

  it("asks for the consumption of a stream", function()
    local function options(body, conf)
      return cjson.decode(call(conf or prepare(), body).sent).stream_options
    end
    assert.same({ include_usage = true }, options('{"model":"m","stream":true}'))
    assert.same({ include_usage = true }, options('{"model":"m","stream":true,"stream_options":null}'))
    assert.same({ include_usage = true, include_obfuscation = false },
      options('{"model":"m","stream":true,"stream_options":{"include_usage":false,"include_obfuscation":false}}'))
    assert.is_nil(options('{"model":"m"}'))
    assert.is_nil(options('{"model":"m","stream":true}', prepare({ stream_usage = false })))
    local own = '{"model":"m","stream":true,"stream_options":{"include_usage":true}}'
    assert.equal(own, call(prepare(), own).sent)
  end)

  it("reads the consumption of a whole answer", function()
    local body = '{"usage":{"prompt_tokens":10,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":4}}}'
    local request = call(prepare(), CHAT)
    assert.equal(body, (answer(request, "application/json", { body:sub(1, 20), body:sub(21), "" })))
    assert.same({ input = 10, cached_input = 4, cache_write = 0, output = 3 }, soaig.llm.call().usage)
    assert.is_true(soaig.llm.call().complete)
    assert.equal(5, request.header["Content-Length"])

    request = call(prepare(), { model = "m" }, { path = "/v1/embeddings" })
    answer(request, "application/json", { '{"usage":{"prompt_tokens":8,"total_tokens":8}}' })
    assert.same({ input = 8, cached_input = 0, cache_write = 0, output = 0 }, soaig.llm.call().usage)

    request = call(prepare(), CHAT)
    answer(request, nil, { "not JSON" })
    assert.is_nil(soaig.llm.call().usage)
  end)

  local STREAM = {
    'data: {"choices":[{"delta":{"content":"say \\"usage\\": {"}}],"usage":null}\n\n',
    'data: {"choices":[{"delta":{}}],"usage":null}\n\n',
    'data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3}}\n\n',
    "data: [DONE]\n\n",
  }

  it("hides the event that the client did not ask for", function()
    local text = table.concat(STREAM)
    local expected = STREAM[1] .. STREAM[2] .. STREAM[4]
    -- Wherever the network cuts the stream.
    for size = 1, #text, 7 do
      local parts = {}
      for i = 1, #text, size do
        parts[#parts + 1] = text:sub(i, i + size - 1)
      end
      parts[#parts + 1] = ""
      local request = call(prepare(), { model = "m", stream = true })
      assert.equal(expected, (answer(request, "text/event-stream; charset=utf-8", parts)))
      assert.is_nil(request.header["Content-Length"])
      assert.same({ input = 10, cached_input = 0, cache_write = 0, output = 3 }, soaig.llm.call().usage)
      assert.equal(4, soaig.llm.call().events)
    end
  end)

  it("sends each event as soon as it is there", function()
    local request = call(prepare(), { model = "m", stream = true })
    local _, shown = answer(request, "text/event-stream", { STREAM[1], "data: {", '"a":1}\n\n', "data: end" })
    assert.same({ STREAM[1], "", 'data: {"a":1}\n\n', "data: end" }, shown)
  end)

  it("leaves a stream as it is when the client asked for the consumption", function()
    local request = call(prepare(), { model = "m", stream = true, stream_options = { include_usage = true } })
    local _, shown = answer(request, "text/event-stream", { STREAM[1] .. "data: ", STREAM[3]:sub(7), "" })
    assert.same({ STREAM[1] .. "data: ", STREAM[3]:sub(7), "" }, shown)
    assert.equal(10, soaig.llm.call().usage.input)
  end)

  it("does not count again an answer that was kept", function()
    local request = call(prepare(), { model = "m", stream = true })
    soaig.llm.call().cached = true
    local shown = answer(request, "text/event-stream", {
      'data: {"choices":[{}],"usage":null}\n\n', 'data: {"choices":[],"usage":{"prompt_tokens":5}}\n\n', "data: [DONE]\n\n",
    })
    assert.equal('data: {"choices":[{}],"usage":null}\n\ndata: [DONE]\n\n', shown)
    assert.is_nil(soaig.llm.call().usage)
  end)

  it("keeps the last text when the consumption comes with it, as Mistral sends it", function()
    local request = call(prepare({ stream_usage = false }), { model = "m", stream = true })
    local event = 'data: {"choices":[{"delta":{"content":"."}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}\n\n'
    assert.equal(event .. STREAM[4], (answer(request, "text/event-stream", { event, STREAM[4] })))
    assert.equal(10, soaig.llm.call().usage.input)
  end)

  it("reads the events of Responses", function()
    local request = call(prepare(), { model = "m", stream = true }, { path = "/v1/responses" })
    answer(request, "text/event-stream", {
      'event: response.created\r\ndata: {"type":"response.created","response":{"usage":null}}\r\n\r\n',
      'event: response.completed\r\ndata: {"type":"response.completed","response":{"usage":{"input_tokens":20,'
        .. '"input_tokens_details":{"cached_tokens":5,"cache_write_tokens":2},"output_tokens":7}}}\r\n\r\n',
    })
    assert.same({ input = 20, cached_input = 5, cache_write = 2, output = 7 }, soaig.llm.call().usage)
  end)

  it("reads the events of Anthropic, whose totals replace each other", function()
    local request = call(prepare({ format = "anthropic" }), { model = "m", stream = true }, { path = "/v1/messages" })
    time = 100.5
    answer(request, "text/event-stream", {
      'event: message_start\ndata: {"type":"message_start","message":{"usage":{"input_tokens":25,'
        .. '"cache_read_input_tokens":100,"cache_creation_input_tokens":10,"output_tokens":1}}}\n\n',
    })
    local llm = soaig.llm.call()
    assert.equal(0.5, llm.first_chunk)
    assert.same({ input = 135, cached_input = 100, cache_write = 10, output = 1 }, llm.usage)
    assert.is_false(llm.complete)
    time = 101
    request.arg[1], request.arg[2] = 'event: message_delta\ndata: {"type":"message_delta","usage":{"output_tokens":15}}\n\n', true
    plugin.body_filter()
    assert.same({ input = 135, cached_input = 100, cache_write = 10, output = 15 }, llm.usage)
    assert.is_true(llm.complete)
    assert.equal(0.5, llm.first_chunk)
  end)

  it("lets an answer that is too long pass without reading it", function()
    local limit = usage.MAX_BYTES
    usage.MAX_BYTES = 10
    local body = '{"usage":{"prompt_tokens":10}}'
    local request = call(prepare(), CHAT)
    assert.equal(body, (answer(request, "application/json", { body:sub(1, 5), body:sub(6), "" })))
    assert.is_nil(soaig.llm.call().usage)
    request = call(prepare(), { model = "m", stream = true })
    local event = "data: " .. ("x"):rep(20)
    assert.equal(event .. "\n", (answer(request, "text/event-stream", { event, "\n" })))
    usage.MAX_BYTES = limit
  end)

  it("does not read the answer to a request without tokens", function()
    local request = call(prepare(), nil, { path = "/v1/models", method = "GET" })
    assert.equal("{}", (answer(request, "application/json", { "{}" })))
    request = helpers.context()
    assert.equal("{}", (answer(request, "application/json", { "{}" })))
  end)
end)
