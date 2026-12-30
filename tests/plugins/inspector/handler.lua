--- Asks a program beside nginx what to do with a body, as the plugins of the marketplace
-- that inspect the requests or change the answers.
local soaig = require "soaig"

local _M = { name = "inspector", version = "1.0.0", priority = 800 }

local MAX_BODY = 10485760

function _M.prepare(config)
  config.socket = soaig.start_engine(_M)
  return config
end

local function ask(conf, body)
  return soaig.http.request("http://inspector/", {
    socket = conf.socket, method = "POST", timeout = 1000, headers = { ["X-Hide"] = conf.hide }, body = body,
  })
end

local function unavailable()
  return soaig.response.error(503, "inspector_unavailable", "The gateway cannot check this now.")
end

function _M.access(conf)
  if conf.hide then
    return soaig.response.hold(function(answer)
      if answer.status ~= 200 then
        return
      end
      local result = ask(conf, answer.body)
      if not result or result.status ~= 200 then
        return unavailable()
      end
      answer.body = result.body
    end, MAX_BODY)
  end
  local verdict = ask(conf, soaig.request.body() or "")
  if not verdict or verdict.status > 499 then
    return unavailable()
  elseif verdict.status ~= 200 then
    return soaig.response.error(403, "request_blocked", "The request looks like an attack.")
  end
end

return _M
