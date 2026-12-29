--- What gRPC asks of the gateway: answers that its clients understand, another
-- location of nginx, and the outcome of a call. A gRPC answer always has the HTTP
-- status 200: its result is in `grpc-status`.
local find = string.find

local _M = {}

local LOCATION = "@grpc"

local UNKNOWN = 2

-- Codes of google.rpc.Code by HTTP status. A route that does not exist is a method
-- that does not exist, as gRPC itself reads a 404.
local CODES = {
  [400] = 3, [401] = 16, [403] = 7, [404] = 12, [408] = 4, [409] = 10, [411] = 3, [413] = 8, [414] = 3, [415] = 12, [421] = 14,
  [429] = 8,
  [500] = 13, [501] = 12, [502] = 14, [503] = 14, [504] = 4,
}

-- The other way round. UNIMPLEMENTED blames the call, not the health of the service.
local STATUSES = {
  [0] = 200, [1] = 499, [2] = 500, [3] = 400, [4] = 504, [5] = 404, [6] = 409, [7] = 403, [8] = 429, [9] = 400,
  [10] = 409, [11] = 400, [12] = 404, [13] = 500, [14] = 503, [15] = 500, [16] = 401,
}

--- True when the client speaks gRPC, whatever the service. gRPC-Web is another
-- protocol, in spite of its name.
function _M.is_call()
  local content_type = ngx.var.http_content_type
  return content_type ~= nil and ngx.req.http_version() >= 2
    and find(content_type, "^application/grpc%f[^%w-]") ~= nil
end

--- True for a path that nginx sends as it is. It would encode anything else, a
-- second time for what the client had encoded: the service would then receive another
-- path than the one that the plugins have seen. No method has such a name.
function _M.is_method(path)
  return find(path, "^[%w/._~!$&'()*+,;=:@-]+$") ~= nil
end

local function encode_message(message)
  return (message:gsub("[^ -$&-~]", function(c)
    return ("%%%02X"):format(c:byte())
  end))
end

--- Turns the answer that is about to leave into an error of gRPC. It has no body.
function _M.set_error(status, message)
  ngx.ctx.soaig_refused = status
  ngx.status = 200
  ngx.header["Content-Type"] = "application/grpc"
  -- nginx then ends the stream with the headers, as gRPC wants without a body.
  ngx.header["Content-Length"] = 0
  ngx.header["grpc-status"] = CODES[status] or UNKNOWN
  ngx.header["grpc-message"] = message and encode_message(message) or nil
end

--- Result of the call for the log phase: the code of gRPC, and the HTTP status that
-- means the same. Returns nothing when the call ended without a result, for
-- instance because the client left.
function _M.outcome()
  local var = ngx.var
  local code = tonumber(var.upstream_trailer_grpc_status or var.sent_http_grpc_status)
  if code then
    return code, ngx.ctx.soaig_refused or STATUSES[code] or 500
  end
end

-- Contexts of the requests that change location, which empties ngx.ctx.
local moving = {}

--- Leaves the request to the location that speaks gRPC to the services.
function _M.proxy(ctx)
  moving[ngx.var.request_id] = ctx
  return ngx.exec(LOCATION)
end

--- Gives its context back to the request, in the new location.
function _M.resume()
  local id = ngx.var.request_id
  ngx.ctx.soaig, moving[id] = moving[id], nil
end

return _M
