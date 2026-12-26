--- Sends the attacks and the refused accesses to a SIEM. A request that has nothing
-- suspicious costs two comparisons.
local ocsf = require "plugins.siem.ocsf"
local soaig = require "soaig"

local _M = { name = "siem", version = "0.1.0", priority = 15 }

-- The findings that have a name of their own among the events. Any other is an attack.
local NAMED = { banned = true, over_limit = true, under_attack = true }
local REFUSALS = { [401] = "unauthorized", [403] = "forbidden" }

local function time_of(event)
  return event.time / 1000
end

function _M.prepare(config)
  local prepared = { secret = config.secret, wanted = {} }
  for _, name in ipairs(config.events) do
    prepared.wanted[name] = true
  end
  prepared.receiver = soaig.receiver.new({
    name = _M.name, config = config, sourcetype = "ocsf:soaig", attribute = "ocsf", time_of = time_of,
  })
  return prepared
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.secret }
end

--- The kind of the event and what a plugin found, or nil when nothing is to be sent.
local function event_of(conf)
  local explained = false
  for _, found in ipairs(soaig.findings.list()) do
    local kind = NAMED[found.finding] and found.finding or "attack"
    if conf.wanted[kind] then
      return kind, found
    end
    explained = explained or found.refused
  end
  -- What another plugin refused for a reason that is not wanted is not an access refused.
  local kind = not explained and not soaig.request.was_sent() and REFUSALS[soaig.response.status()]
  if kind and conf.wanted[kind] then
    return kind, { refused = true }
  end
end

function _M.log(conf)
  local kind, found = event_of(conf)
  if not kind then
    return
  end
  -- A plugin that only detects lets another one refuse the request.
  local refused = found.refused or (not soaig.request.was_sent() and soaig.response.status() >= 400)
  conf.receiver:push(ocsf.event(kind, refused, found, soaig.request.summary()))
end

return _M
