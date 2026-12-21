--- Changes the headers of the response sent to the client.
local soaig = require "soaig"

local _M = { name = "response-transformer", version = "0.1.0", priority = 750 }

function _M.header_filter(conf)
  for _, name in ipairs(conf.headers.remove) do
    soaig.response.set_header(name, nil)
  end
  for name, value in pairs(conf.headers.set) do
    soaig.response.set_header(name, value)
  end
end

return _M
