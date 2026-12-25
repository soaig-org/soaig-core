--- Sends an entry for each request to an HTTP server.
local soaig = require "soaig"

local _M = { name = "http-log", version = "0.3.0", priority = 20 }

local function started_at(entry)
  return entry.started_at
end

function _M.prepare(config)
  return {
    secret = config.secret,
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

function _M.log(conf)
  conf.receiver:push(soaig.request.summary())
end

return _M
