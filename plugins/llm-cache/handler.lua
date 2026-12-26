--- Gives again the answer of a model to a request that is exactly the same.
local answers = require "plugins.llm-cache.answer"
local cjson = require "cjson.safe"
local resty_sha256 = require "resty.sha256"
local soaig = require "soaig"
local to_hex = require("resty.string").to_hex

-- After agent-guard, so that a loop is still seen. Before token-budget: an answer that
-- costs nothing takes nothing from a budget.
local _M = { name = "llm-cache", version = "0.1.2", priority = 765 }

local REQUESTS = "soaig_llm_cache_requests_total"
soaig.metrics.define(REQUESTS, "counter", "Calls to a model that the cache could answer, by result.")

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
      options[#options + 1] = { name, value }
    end
  end
  table.sort(options, function(a, b) return a[1] < b[1] end)
  return options
end

--- Name of the answer to this request, as the provider would receive it, or nil when
-- the request cannot be read.
local function key_of(conf)
  local body = soaig.request.body()
  if not body then
    return nil
  end
  local sha = resty_sha256:new()
  sha:update(cjson.encode({
    conf._id, conf.generation, client_of(conf), soaig.route.get().id, soaig.service.get().id,
    soaig.request.path(), ngx.var.args or "", options_of_provider(),
  }))
  sha:update(body)
  return "llm-cache:" .. to_hex(sha:final())
end

--- An answer is one line of JSON that describes it, then its body.
local function read(key, shared)
  local value = soaig.cache.get(key, shared)
  if not value then
    return nil
  end
  local line_end = value:find("\n", 1, true)
  local answer = cjson.decode(value:sub(1, line_end - 1))
  answer.body = value:sub(line_end + 1)
  return answer
end

--- Notes the answer of the provider, as it was given: llm-proxy then hides again what
-- this client did not ask for.
local function watch(conf, state, operation)
  local chunks, size = {}, 0
  local function head(status, headers)
    local kind = headers["content-type"]
    state.kept = status == 200 and type(kind) == "string" and not headers["content-encoding"]
    state.kind = kind
  end
  local function chunk(text, last)
    size = size + #text
    if not state.kept or size > conf.max_bytes then
      state.kept, chunks = false, {}
      return
    end
    chunks[#chunks + 1] = text
    if not last then
      return
    end
    local body = table.concat(chunks)
    if answers.is_whole(operation, state.kind:find("text/event-stream", 1, true) ~= nil, body) then
      -- The other headers tell the limits and the number of the call that was paid.
      local description = cjson.encode({ kind = state.kind, at = ngx.time() })
      soaig.cache.set(state.key, description .. "\n" .. body, conf.ttl, conf.shared)
    end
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

function _M.access(conf)
  local call = soaig.llm.call()
  if not call then
    soaig.log.error("llm-cache: llm-proxy must run on the same route")
    return
  end
  local wished = wish()
  if not call.operation or wished == "no-store" or not answers.is_repeatable(call.request) then
    return
  end
  local state = soaig.state("llm-cache")
  state.key = key_of(conf)
  if not state.key then
    return
  end
  local answer = not wished and read(state.key, conf.shared)
  if answer then
    call.cached = true
    state.result = "hit"
    return soaig.response.replay(200, { ["content-type"] = answer.kind, age = math.max(0, ngx.time() - answer.at) }, answer.body)
  end
  state.result, state.reason = "miss", wished and "request" or "miss"
  watch(conf, state, call.operation)
end

--- Tells the client what the cache did, in the words of RFC 9211.
function _M.header_filter()
  local state = soaig.state("llm-cache")
  if state.result == "hit" then
    soaig.response.add_header("Cache-Status", "Soaig; hit")
  elseif state.result then
    soaig.response.add_header("Cache-Status", "Soaig; fwd=" .. state.reason .. (state.kept and "; stored" or ""))
  end
end

function _M.log()
  local result = soaig.state("llm-cache").result
  if not result then
    return
  end
  soaig.request.annotate("cache", result)
  local route = soaig.route.get()
  soaig.metrics.inc(REQUESTS, soaig.metrics.labels({
    { "workspace", route.workspace }, { "route", route.name }, { "result", result },
  }))
end

return _M
