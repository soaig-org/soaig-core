--- Sends an entry for each request to an HTTP server.
local soaig = require "soaig"

local _M = { name = "http-log", version = "0.3.0", priority = 20 }

local function started_at(entry)
  return entry.started_at
end

function _M.prepare(config)
  return {
    secret = config.secret,
    -- A configuration saved before the option existed sends everything.
    ratio = config.sampling_ratio or 1,
    receiver = soaig.receiver.new({
      name = _M.name, config = config, sourcetype = "soaig:access", attribute = "soaig",
      time_of = started_at,
    }),
  }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.secret }
end

--- Whether the request must be known: it failed, a service failed before another one
-- answered, or a plugin found something. A failed gRPC call has the status of its error.
local function matters()
  return soaig.response.status() >= 400 or soaig.request.failures() ~= nil or #soaig.findings.list() > 0
end

function _M.log(conf)
  local sampled = conf.ratio < 1 and not matters()
  if sampled and math.random() >= conf.ratio then
    return
  end
  local entry = soaig.request.summary()
  if sampled then
    entry.sampling_ratio = conf.ratio
  end
  conf.receiver:push(entry)
end

return _M
