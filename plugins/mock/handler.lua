--- Answers with a fixed response, without calling the service.
local soaig = require "soaig"

-- After the plugins that may refuse or count a request: a mocked API keeps its
-- authentication and its quotas.
local _M = { name = "mock", version = "0.1.0", priority = 700 }

local function has_content_type(headers)
  for name in pairs(headers) do
    if name:lower() == "content-type" then
      return true
    end
  end
  return false
end

function _M.prepare(config)
  local headers = {}
  for name, value in pairs(config.headers) do
    headers[name] = value
  end
  if config.body and not has_content_type(headers) then
    headers["Content-Type"] = "application/json; charset=utf-8"
  end
  return {
    status = config.status,
    headers = headers,
    -- The SDK ends the body with a line break: do not send two.
    body = config.body and config.body:gsub("\n$", "") or nil,
    delay = config.delay / 1000,
  }
end

function _M.access(conf)
  if conf.delay > 0 then
    ngx.sleep(conf.delay)
  end
  return soaig.response.exit(conf.status, conf.body, conf.headers)
end

return _M
