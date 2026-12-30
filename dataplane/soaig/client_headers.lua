--- What the client sent in the headers that say how to answer it. Some plugins change them
-- for the service, before others look at the answer.
local _M = {}

-- Variables of nginx, by lowercase name.
local KEPT = {
  ["accept-encoding"] = "http_accept_encoding", authorization = "http_authorization", cookie = "http_cookie",
}

--- Remembers a header before it changes. The first value is the one of the client.
function _M.keep(ctx, name)
  local variable = KEPT[name:lower()]
  if not variable then
    return
  end
  ctx.client_headers = ctx.client_headers or {}
  if ctx.client_headers[variable] == nil then
    ctx.client_headers[variable] = ngx.var[variable] or false
  end
end

--- Returns the value that the client sent, or nil.
function _M.get(ctx, name)
  local variable = KEPT[name:lower()]
  local kept = ctx.client_headers and ctx.client_headers[variable]
  if kept == nil then
    return ngx.var[variable]
  end
  return kept or nil
end

return _M
