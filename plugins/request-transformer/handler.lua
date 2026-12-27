--- Changes the headers and the query of the request sent to the upstream.
local soaig = require "soaig"

--- Joins a value to the ones that the client sent, as HTTP allows.
local function add_header(name, value)
  local sent = soaig.request.headers()[name]
  if type(sent) == "table" then
    sent = table.concat(sent, ",")
  end
  soaig.request.set_header(name, sent and sent .. "," .. value or value)
end

local _M = { name = "request-transformer", version = "0.3.0", priority = 800 }

function _M.access(conf)
  if conf.headers then
    for _, name in ipairs(conf.headers.remove) do
      soaig.request.clear_header(name)
    end
    for name, value in pairs(conf.headers.set) do
      soaig.request.set_header(name, value)
    end
    for name, value in pairs(conf.headers.add or {}) do -- nil when it was saved before this option
      add_header(name, value)
    end
  end
  if conf.query then
    soaig.request.change_query(conf.query.remove, conf.query.set)
  end
end

return _M
