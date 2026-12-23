--- Refuses requests whose body is too large.
local soaig = require "soaig"

local _M = { name = "request-size-limiting", version = "0.1.1", priority = 940 }

function _M.access(conf)
  local size = soaig.request.body_size()
  if not size then
    return soaig.response.error(411, "length_required", "The Content-Length header is required.")
  end
  if size > conf.max_bytes then
    return soaig.response.error(413, "request_too_large", "The request body is too large.")
  end
end

return _M
