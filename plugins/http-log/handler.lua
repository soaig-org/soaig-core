--- Sends an entry for each request to an HTTP server.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "http-log", version = "0.2.0", priority = 20 }

function _M.prepare(config)
  local headers = { ["Content-Type"] = "application/json" }
  for name, value in pairs(config.headers) do
    headers[name] = value
  end
  return {
    queue = soaig.queue.new({
      name = "http-log",
      size = config.batch_size,
      interval = config.flush_interval,
      send = function(entries)
        return soaig.http.post(config.url, headers, cjson.encode(entries))
      end,
    }),
  }
end

function _M.log(conf)
  conf.queue:push(soaig.request.summary())
end

return _M
