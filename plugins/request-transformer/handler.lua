--- Changes the headers and the query of the request sent to the upstream.
local soaig = require "soaig"

local _M = { name = "request-transformer", version = "0.1.0", priority = 800 }

function _M.access(conf)
  if conf.headers then
    for _, name in ipairs(conf.headers.remove) do
      soaig.request.clear_header(name)
    end
    for name, value in pairs(conf.headers.set) do
      soaig.request.set_header(name, value)
    end
  end
  if conf.query then
    soaig.request.change_query(conf.query.remove, conf.query.set)
  end
end

return _M
