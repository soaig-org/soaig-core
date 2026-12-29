--- Gives every request an identifier, sent to the upstream and to the client.
local soaig = require "soaig"

local _M = { name = "correlation-id", version = "0.2.1", priority = 3000 }

-- What a client sends ends up in logs: accept only harmless identifiers.
local PATTERN = "^[%w%-_.:]+$"
local MAX_LENGTH = 128

function _M.access(conf)
  local id = soaig.request.header(conf.header_name)
  if not id or not conf.accept_client_id or #id > MAX_LENGTH or not id:find(PATTERN) then
    id = ngx.var.request_id
  end
  -- Also when the client chose it: it may have sent the header several times.
  soaig.request.set_header(conf.header_name, id)
  soaig.state("correlation-id").id = id
end

function _M.header_filter(conf)
  local id = soaig.state("correlation-id").id
  if id and conf.echo then
    soaig.response.set_header(conf.header_name, id)
  end
end

return _M
