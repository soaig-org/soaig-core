--- Gives again the final answer of an agent when the same question comes back in other
-- words. Everything else in the request must be the same.
local cjson = require "cjson.safe"
local conversation = require "plugins.semantic-cache.conversation"
local models = require "plugins.semantic-cache.models"
local questions = require "plugins.semantic-cache.questions"
local resty_sha256 = require "resty.sha256"
local soaig = require "soaig"
local to_hex = require("resty.string").to_hex

-- After llm-cache, which costs nothing. Before token-budget: an answer that the model does
-- not write takes nothing from a budget.
local _M = { name = "semantic-cache", version = "0.1.0", priority = 764 }

local REQUESTS = "soaig_semantic_cache_requests_total"
soaig.metrics.define(REQUESTS, "counter", "Questions of agents that the semantic cache looked for, by result.")

-- How long an agent may work on a question before its vector is forgotten.
local VECTOR_SECONDS = 3600

local OPERATIONS = { chat = true, messages = true }

function _M.prepare(config)
  local conf = {}
  for name, value in pairs(config) do
    conf[name] = value
  end
  conf.embeddings = models.prepare(config.embeddings, config.timeout)
  conf.judge = models.prepare(config.judge, config.timeout)
  conf.reusable = {}
  for _, tool in ipairs(config.tools) do
    conf.reusable[tool] = true
  end
  return conf
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.embeddings.secret, conf.judge.secret ~= conf.embeddings.secret and conf.judge.secret or nil }
end

--- Hexadecimal SHA-256. The one of the SDK remembers what it reads, and a conversation is long.
local function digest_of(text)
  local sha = resty_sha256:new()
  sha:update(text)
  return to_hex(sha:final())
end

local function client_of(conf)
  if not conf.per_client then
    return "all"
  end
  local consumer = soaig.consumer.get()
  if consumer then
    return "consumer:" .. consumer.id
  end
  -- Several people may share an address: what each one presented tells them apart.
  local proof = soaig.credentials.proof()
  return proof and "proof:" .. proof or "ip:" .. soaig.request.ip()
end

--- Headers by which a client chooses a version or a feature of the provider.
local function options_of_provider()
  local options = {}
  for name, value in pairs(soaig.request.headers()) do
    if name:find("^anthropic%-") or name:find("^openai%-") then
      options[#options + 1] = name .. "=" .. cjson.encode(value)
    end
  end
  table.sort(options)
  return options
end

--- Name of the questions that this one may be compared with.
local function key_of(conf, call, context)
  return "semantic-cache:" .. digest_of(cjson.encode({
    conf._id, conf.generation, conf.embeddings.service, conf.embeddings.model, client_of(conf), soaig.route.get().id,
    soaig.service.get().id, soaig.request.path(), ngx.var.args or "", call.model or "", options_of_provider(), context,
  }))
end

--- An answer is one line of JSON that describes it, then its body.
local function read_answer(key, digest)
  local value = soaig.cache.get(key .. ":" .. digest)
  if not value then
    return nil
  end
  local line_end = value:find("\n", 1, true)
  local answer = cjson.decode(value:sub(1, line_end - 1))
  answer.body = value:sub(line_end + 1)
  return answer
end

local function write_answer(conf, key, digest, answer)
  local seconds = conf.ttl - (ngx.time() - answer.at)
  if seconds > 0 then
    soaig.cache.set(key .. ":" .. digest, cjson.encode({ kind = answer.kind, at = answer.at }) .. "\n" .. answer.body, seconds)
  end
end

--- Vector of the question. The steps of an agent all have the same one.
local function vector_of(conf, question)
  local key = "semantic-cache:vector:" .. digest_of(conf.embeddings.service .. "\0" .. conf.embeddings.model
    .. "\0" .. question.text)
  local vector = soaig.cache.get(key)
  if not vector then
    vector = models.embed(conf.embeddings, question.text)
    if vector then
      soaig.cache.set(key, vector, VECTOR_SECONDS)
    end
  end
  return vector
end

--- Looks for an answer to the question. Returns what happened, for the header, the logs
-- and the metrics, then the answer and the close question if any:
--   same      the same words
--   similar   other words, and the judge agrees
--   rejected  other words, and the judge does not
--   miss      nothing close
--   error     a model did not answer
local function find(conf, state)
  local question = state.question
  local answer = read_answer(state.key, question.digest)
  if answer then
    return "same", answer
  end
  question.vector = vector_of(conf, question)
  if not question.vector then
    return "error"
  end
  local close = questions.nearest(state.key, question, conf.similarity)
  answer = close and read_answer(state.key, close.digest)
  if not answer then
    return "miss"
  end
  local agrees = models.agrees(conf.judge, question.text, close.text)
  if agrees then
    return "similar", answer, close
  end
  return agrees == nil and "error" or "rejected", nil, close
end

--- Keeps the answer of the model when it ends the work of the agent.
local function watch(conf, state, operation)
  local chunks, size, kind = {}, 0, nil
  local function head(status, headers)
    if status == 200 and not headers["content-encoding"] then
      kind = headers["content-type"]
    end
  end
  local function chunk(text, last)
    size = size + #text
    if type(kind) ~= "string" or size > conf.max_bytes then
      kind, chunks = nil, {}
      return
    end
    chunks[#chunks + 1] = text
    if not last then
      return
    end
    local body, question = table.concat(chunks), state.question
    if not conversation.is_final(operation, kind:find("text/event-stream", 1, true) ~= nil, body) then
      return
    end
    if question.vector and not read_answer(state.key, question.digest) then
      questions.add(state.key, question, conf.ttl)
    end
    write_answer(conf, state.key, question.digest, { kind = kind, at = ngx.time(), body = body })
  end
  soaig.response.observe({ head = head, chunk = chunk })
end

--- What the client asks to the cache: "no-store" to stay out of it, "no-cache" for a new
-- answer in place of the one that is kept, or nil.
local function wish()
  local value = soaig.request.header("cache-control")
  value = type(value) == "string" and value:lower() or ""
  return value:find("no-store", 1, true) and "no-store" or value:find("no-cache", 1, true) and "no-cache" or nil
end

--- What the agent is working on, or nil when its answer cannot be kept: it depends on
-- something that the gateway does not see, or on a tool that nobody listed.
local function read_call(conf, call)
  if not OPERATIONS[call.operation] then
    return nil
  end
  local read = conversation.read(call.request)
  for _, tool in ipairs(read and read.tools or {}) do
    if not conf.reusable[tool] then
      return nil
    end
  end
  return read
end

local function serve(call, state, answer)
  call.cached = true
  state.served = true
  return soaig.response.replay(200, { ["content-type"] = answer.kind, age = math.max(0, ngx.time() - answer.at) }, answer.body)
end

--- Looks for an answer to a new question. Returns true once it is given.
local function answer_question(conf, state, call)
  local result, answer, close = find(conf, state)
  state.result, state.close = result, close
  if not answer or conf.mode ~= "serve" then
    return false
  end
  if result == "similar" then
    -- The next one with these words needs no model.
    write_answer(conf, state.key, state.question.digest, answer)
  end
  serve(call, state, answer)
  return true
end

function _M.access(conf)
  local call = soaig.llm.call()
  if not call then
    soaig.log.error("semantic-cache: llm-proxy must run on the same route")
    return
  end
  local wished = wish()
  local read = wished ~= "no-store" and read_call(conf, call)
  if not read then
    return
  end
  local state = soaig.state(_M.name)
  state.key = key_of(conf, call, read.context)
  state.question = { text = read.question, digest = digest_of(read.question) }
  if read.tools[1] or wished then
    -- The agent has begun, or its client wants a new answer: there is only one to keep.
    state.question.vector = vector_of(conf, state.question)
  elseif answer_question(conf, state, call) then
    return
  end
  watch(conf, state, call.operation)
end

--- Tells the client what the cache did, in the words of RFC 9211.
function _M.header_filter()
  local state = soaig.state(_M.name)
  if state.result then
    soaig.response.add_header("Cache-Status",
      "Soaig-Semantic; " .. (state.served and "hit" or "fwd=miss") .. "; detail=" .. state.result)
  end
end

--- What the logs say of the question.
local function describe(conf, state)
  local close = state.close or {}
  return {
    result = state.result,
    served = state.served or false,
    similarity = close.similarity,
    question = conf.log_questions and state.question.text or nil,
    close_question = conf.log_questions and close.text or nil,
  }
end

function _M.log(conf)
  local state = soaig.state(_M.name)
  if not state.result then
    return
  end
  soaig.request.annotate("semantic_cache", describe(conf, state))
  local route = soaig.route.get()
  soaig.metrics.inc(REQUESTS, soaig.metrics.labels({
    { "workspace", route.workspace }, { "route", route.name }, { "result", state.result },
    { "served", tostring(state.served or false) },
  }))
end

return _M
