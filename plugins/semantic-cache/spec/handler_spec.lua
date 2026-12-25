local cjson = require "cjson.safe"
local metrics = require "soaig.metrics"
local plugin = require "plugins.semantic-cache.handler"
local soaig = require "soaig"

describe("semantic-cache", function()
  local config, conf, now, calls, vectors, verdict, failure
  local service_call, secret

  -- What the models of embeddings and of comparison answer.
  local function answer_models(name, path, options)
    local sent = cjson.decode(options.body)
    calls[#calls + 1] = { name = name, path = path, sent = sent, options = options }
    if failure then
      return failure.response, failure.message
    elseif path == "/embeddings" then
      return { status = 200, body = cjson.encode({ data = { { embedding = vectors[sent.input] or { 0, 0, 1 } } }, usage = { total_tokens = 5 } }) }
    end
    return { status = 200, body = cjson.encode({ choices = { { message = { content = verdict } } } }) }
  end

  before_each(function()
    now, calls, verdict, failure = 1000, {}, "Yes.", nil
    vectors = { ["How do I pay?"] = { 1, 0, 0 }, ["What are the ways to pay?"] = { 0.9, 0.1, 0 }, ["Who are you?"] = { 0, 1, 0 } }
    config = {
      _id = "p1", mode = "serve", ttl = 60, similarity = 0.8, tools = { "search" }, per_client = true, timeout = 2000,
      max_bytes = 1000, log_questions = false, generation = 1,
      embeddings = { provider = "mistral", model = "embed" }, judge = { provider = "mine", model = "small" },
    }
    conf = plugin.prepare(config)
    service_call, secret = soaig.service.call, soaig.secrets.get
    soaig.service.call = answer_models
    soaig.secrets.get = function(name) return name == "mistral" and "key" or nil end
  end)
  after_each(function()
    soaig.service.call, soaig.secrets.get = service_call, secret
    helpers.reset()
  end)

  local function final(text)
    return cjson.encode({ choices = { { finish_reason = "stop", message = { content = text } } } })
  end
  local CALLS_TOOL = '{"choices":[{"finish_reason":"tool_calls"}]}'

  --- Shows the answer of the provider to the plugin. Returns what the client receives.
  local function answer(request, options)
    local observer = (request.ctx.soaig.observers or {})[1]
    local body = request.exited and request.body() or options.answer or final("new")
    if observer then
      observer.head(options.gives_status or 200, options.gives or { ["content-type"] = "application/json" })
      observer.chunk(body:sub(1, 3), false)
      observer.chunk(body:sub(4), true)
    end
    return body
  end

  --- Plays a call of an agent. Returns what it receives, the header of the cache and the request.
  local function ask(question, options)
    options = options or {}
    local messages = { { role = "user", content = question } }
    if options.tool then
      messages[2] = { role = "assistant", tool_calls = { { type = "function", ["function"] = { name = options.tool } } } }
      messages[3] = { role = "tool", content = "found" }
    end
    local request = helpers.context(options)
    request.ctx.soaig.credential = options.credential
    request.time = function() return now end
    request.now = function() return now end
    if options.llm ~= false then
      soaig.llm.start({ operation = options.operation or "chat", model = "m", request = { messages = messages } })
    end
    plugin.access(conf)
    local body = answer(request, options)
    plugin.header_filter()
    plugin.log(conf)
    return body, request.header["Cache-Status"], request
  end

  local OLD = { answer = final("old") }

  it("gives again the answer to the same question", function()
    local body, status = ask("How do I pay?", OLD)
    assert.equal(OLD.answer, body)
    assert.equal("Soaig-Semantic; fwd=miss; detail=miss", status)
    now = now + 5
    local request
    body, status, request = ask("How do I pay?")
    assert.equal(OLD.answer, body)
    assert.equal("Soaig-Semantic; hit; detail=same", status)
    assert.equal(5, request.header.age)
    assert.is_true(soaig.llm.call().cached)
    assert.equal(1, #calls)
    assert.equal("Bearer key", calls[1].options.headers.Authorization)
    metrics.flush()
    local text = metrics.render()
    assert.matches('soaig_semantic_cache_requests_total{workspace="default",route="orders",result="same",served="true"} 1', text, 1, true)
    assert.matches('soaig_semantic_cache_tokens_total{workspace="default",route="orders",model="embed"} 5', text, 1, true)
  end)

  it("gives the answer to a question that means the same", function()
    ask("How do I pay?", OLD)
    now = now + 50
    local body, status, request = ask("What are the ways to pay?")
    assert.equal(OLD.answer, body)
    assert.equal("Soaig-Semantic; hit; detail=similar", status)
    local note = request.ctx.soaig.annotations.semantic_cache
    assert.is_true(note.served and note.similarity > 0.9)
    assert.is_nil(note.question)
    assert.same({ a = "What are the ways to pay?", b = "How do I pay?" }, cjson.decode(calls[3].sent.messages[2].content))
    assert.is_nil(calls[3].options.headers.Authorization)
    -- These words are known now, until the first answer expires.
    local count = #calls
    assert.equal("Soaig-Semantic; hit; detail=same", select(2, ask("What are the ways to pay?")))
    assert.equal(count, #calls)
  end)

  it("does not when the judge has a doubt, nor for another question", function()
    ask("How do I pay?", OLD)
    assert.equal("Soaig-Semantic; fwd=miss; detail=miss", select(2, ask("Who are you?")))
    verdict = "No, one is about something else."
    assert.equal("Soaig-Semantic; fwd=miss; detail=rejected", select(2, ask("What are the ways to pay?")))
    verdict = cjson.null
    vectors["Pay?"] = { 1, 0, 0 }
    assert.equal("Soaig-Semantic; fwd=miss; detail=rejected", select(2, ask("Pay?")))
  end)

  it("never mixes questions whose numbers or addresses differ", function()
    for _, question in ipairs({ "Sales of 2025?", "Sales of 2026?", "Mail a@b.c", "Mail d@b.c", "Read http://a/", "Read http://b/" }) do
      vectors[question] = { 1, 0, 0 }
      assert.equal("Soaig-Semantic; fwd=miss; detail=miss", select(2, ask(question)))
    end
    vectors["The sales of 2025."] = { 1, 0, 0 }
    assert.equal("Soaig-Semantic; hit; detail=similar", select(2, ask("The sales of 2025.")))
  end)

  it("serves nothing while it observes", function()
    config.mode, config.log_questions = "observe", true
    conf = plugin.prepare(config)
    ask("How do I pay?", OLD)
    local body, status, request = ask("What are the ways to pay?")
    assert.equal(final("new"), body)
    assert.equal("Soaig-Semantic; fwd=miss; detail=similar", status)
    local note = request.ctx.soaig.annotations.semantic_cache
    assert.is_false(note.served)
    assert.equal("What are the ways to pay?", note.question)
    assert.equal("How do I pay?", note.close_question)
    assert.equal("Soaig-Semantic; fwd=miss; detail=same", select(2, ask("How do I pay?")))
  end)

  it("keeps the last answer of an agent, when it only called the listed tools", function()
    ask("How do I pay?", { answer = CALLS_TOOL })
    local _, status = ask("How do I pay?", { tool = "search", answer = OLD.answer })
    assert.is_nil(status)
    -- One vector for both steps.
    assert.equal(1, #calls)
    assert.equal(OLD.answer, (ask("What are the ways to pay?")))

    ask("Who are you?", { answer = CALLS_TOOL })
    ask("Who are you?", { tool = "send_mail", answer = OLD.answer })
    assert.equal(final("new"), (ask("Who are you?")))
  end)

  it("keeps clients, options and generations apart", function()
    ask("How do I pay?", { consumer = { id = "c1" }, answer = OLD.answer })
    for _, options in ipairs({
      { consumer = { id = "c2" } }, {}, { consumer = { id = "c1" }, path = "/v2" },
      { consumer = { id = "c1" }, headers = { ["OpenAI-Project"] = "p", ["OpenAI-Organization"] = "o" } },
    }) do
      assert.equal(final("new"), (ask("How do I pay?", options)))
    end
    config.generation, config.per_client = 2, false
    conf = plugin.prepare(config)
    assert.equal(final("new"), (ask("How do I pay?", { consumer = { id = "c1" } })))
    assert.equal("Soaig-Semantic; hit; detail=same", select(2, ask("How do I pay?", { consumer = { id = "c2" } })))
  end)

  it("keeps apart the people behind one address, by the token that was accepted", function()
    local ann = { proof = "token-a" }
    ask("How do I pay?", { credential = ann, answer = OLD.answer })
    assert.equal(final("new"), (ask("How do I pay?", { credential = { proof = "token-b" } })))
    assert.equal(final("new"), (ask("How do I pay?")))
    assert.equal(OLD.answer, (ask("How do I pay?", { credential = ann })))
  end)

  it("knows a consumer again when its token is renewed", function()
    ask("How do I pay?", { consumer = { id = "c1" }, credential = { proof = "token-a" }, answer = OLD.answer })
    assert.equal(OLD.answer, (ask("How do I pay?", { consumer = { id = "c1" }, credential = { proof = "token-b" } })))
  end)

  it("lets the client ask for a new answer", function()
    ask("How do I pay?", OLD)
    local body, status = ask("How do I pay?", { headers = { ["Cache-Control"] = "no-store" } })
    assert.equal(final("new"), body)
    assert.is_nil(status)
    assert.equal(OLD.answer, (ask("How do I pay?")))
    ask("How do I pay?", { headers = { ["Cache-Control"] = "No-Cache" }, answer = final("newer") })
    assert.equal(final("newer"), (ask("How do I pay?")))
  end)

  it("leaves alone what it cannot keep", function()
    for _, options in ipairs({
      { llm = false }, { operation = "embeddings" }, { gives_status = 500 }, { answer = CALLS_TOOL }, { gives = {} },
      { gives = { ["content-type"] = "application/json", ["content-encoding"] = "br" } }, { answer = final(("x"):rep(1000)) },
    }) do
      ask("How do I pay?", options)
      assert.equal("Soaig-Semantic; fwd=miss; detail=miss", select(2, ask("How do I pay?")))
      helpers.reset()
    end
  end)

  it("does not answer with what has expired", function()
    ask("How do I pay?", OLD)
    now = now + 60
    ask("What are the ways to pay?")
    now = now - 60
    -- The second question was not kept with the answer of the first.
    local _, status = ask("What are the ways to pay?")
    assert.equal("Soaig-Semantic; hit; detail=similar", status)
  end)

  it("goes on without the models when they fail", function()
    for _, case in ipairs({
      { message = "timeout" }, { response = { status = 500 } }, { response = { status = 200, body = "no" } },
    }) do
      failure = case
      calls = {}
      conf = plugin.prepare(config)
      local _, status, request = ask("How do I pay?")
      assert.equal("Soaig-Semantic; fwd=miss; detail=error", status)
      assert.matches("embed of mistral does not answer", request.logs[1].message, 1, true)
      -- The worker does without it for a while.
      ask("Who are you?")
      assert.equal(1, #calls)
      now = now + 10
      ask("Where are you?")
      assert.equal(2, #calls)
      helpers.reset()
    end
    -- A question that is refused says nothing of the next one.
    failure = { response = { status = 400 } }
    conf = plugin.prepare(config)
    ask("How do I pay?")
    failure = nil
    assert.equal("Soaig-Semantic; fwd=miss; detail=miss", select(2, ask("Who are you?")))
  end)

  it("goes on without the judge", function()
    ask("How do I pay?", OLD)
    conf.judge.resumes_at = now + 1
    assert.equal("Soaig-Semantic; fwd=miss; detail=error", select(2, ask("What are the ways to pay?")))
  end)

  it("needs vectors that mean something, and the key of the provider", function()
    vectors["How do I pay?"] = { 0, 0 }
    assert.equal("Soaig-Semantic; fwd=miss; detail=error", select(2, ask("How do I pay?")))
    soaig.secrets.get = function() end
    local _, _, request = ask("Who are you?")
    assert.matches("no secret named mistral", request.logs[1].message, 1, true)
    assert.same({ "mistral" }, plugin.secrets(conf))
    config.judge = { provider = "mine", model = "m", secret = "other" }
    assert.same({ "mistral", "other" }, plugin.secrets(plugin.prepare(config)))
  end)

  it("replaces a question when there are too many", function()
    local questions = require "plugins.semantic-cache.questions"
    helpers.context()
    local digest = ("d"):rep(64)
    for i = 1, 1001 do
      questions.add("k", { digest = digest, vector = "ab", text = "q" .. i }, 60)
    end
    assert.equal("1000", soaig.cache.get("k:size"))
    assert.is_table(questions.nearest("k", { vector = "ab", text = "q500" }, 0.9))
  end)
end)
