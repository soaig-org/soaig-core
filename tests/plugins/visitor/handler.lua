--- Takes the address of the client from a header, as the plugins of the marketplace that
-- know a CDN. It believes everyone: only for the tests.
local soaig = require "soaig"

local _M = { name = "visitor", version = "1.0.0", priority = 2200 }

function _M.access(conf)
  soaig.request.set_ip(soaig.request.header(conf.header_name))
end

return _M
