--- Stops an agent that repeats the same tool call, or whose session has made too
-- many calls or consumed too many tokens.
local history = require "plugins.agent-guard.history"
local soaig = require "soaig"

local _M = { name = "agent-guard", version = "0.1.1", priority = 770 }

--- Start of the counters of the session, or nil when there is none to limit.
local function session_of(conf)
  local id = (conf.max_calls or conf.max_tokens) and soaig.request.header(conf.session_header)
  if not id or id == "" then
    return nil
  end
  -- A client cannot use up the session of another one.
  local consumer = soaig.consumer.get()
  local owner = consumer and consumer.id or soaig.request.ip()
  return conf._id .. ":" .. owner .. ":" .. soaig.crypto.sha256(id) .. ":"
end

local function add(conf, key, amount)
  local value, err = soaig.counters.add(key, amount, conf.session_ttl, conf.shared)
  if not value then
    -- Never block traffic because memory is full.
    soaig.log.error("agent-guard: counter not updated: ", err)
  end
  return value or 0
end

local function too_long(message)
  return soaig.llm.refuse(429, "session_limit_reached", message)
end

local function loops(conf, call)
  return conf.max_repeats > 0 and call.operation ~= "embeddings"
    and history.repeats(call.operation, call.request, conf.max_repeats) >= conf.max_repeats
end

function _M.access(conf)
  local call = soaig.llm.call()
  if not call then
    soaig.log.error("agent-guard: llm-proxy must run on the same route")
    return soaig.llm.refuse(500, "internal_error", "The gateway cannot check this request.")
  end
  if not call.operation then
    return
  end
  if loops(conf, call) then
    return soaig.llm.refuse(400, "agent_loop_detected",
      "The agent made the same tool call " .. conf.max_repeats .. " times in a row.")
  end
  local session = session_of(conf)
  if not session then
    return
  end
  if conf.max_tokens and soaig.counters.get(session .. "tokens") >= conf.max_tokens then
    return too_long("This session has consumed its " .. conf.max_tokens .. " tokens.")
  end
  if conf.max_calls and add(conf, session .. "calls", 1) > conf.max_calls then
    add(conf, session .. "calls", -1)
    return too_long("This session has made its " .. conf.max_calls .. " calls.")
  end
  soaig.state("agent-guard").session = session
end

function _M.log(conf)
  local session, call = soaig.state("agent-guard").session, soaig.llm.call()
  if session and conf.max_tokens and call.usage then
    add(conf, session .. "tokens", call.usage.input + call.usage.output)
  end
end

return _M
