--- Answers that a plugin changes as a whole. The filters of nginx see an answer pass by
-- parts and cannot wait, for another process for instance. So the request goes to a
-- location that calls the service, keeps its answer, lets the plugin change it, and only
-- then answers the client.
local client_headers = require "soaig.client_headers"

local _M = {}

-- See nginx.conf: the location that waits, and the one that calls the service.
local WAITS = "@held"
local CALLS = "/.soaig/held"

-- Kinds of answers that may never end.
local STREAMS = { ["text/event-stream"] = true, ["application/x-ndjson"] = true }

-- What nginx writes itself for the new body.
local OF_THE_BODY = { ["content-length"] = true, ["transfer-encoding"] = true, connection = true }

-- What a request asks of the bytes of the answer, which are not the ones that the client
-- receives. A connection that changes its protocol has no answer to keep.
local ABOUT_BYTES = { "Accept-Encoding", "Range", "If-Range", "Upgrade" }

-- Contexts of the requests that change location, which empties ngx.ctx.
local waiting = {}

--- Asks to keep the answer, see soaig.response.hold.
function _M.register(ctx, change, max_size)
  local held = ctx.held or { changes = {}, max_size = max_size }
  held.changes[#held.changes + 1] = change
  held.max_size = math.min(held.max_size, max_size)
  ctx.held = held
  for _, name in ipairs(ABOUT_BYTES) do
    client_headers.keep(ctx, name)
    ngx.req.clear_header(name)
  end
end

--- Moves the request where its answer is kept.
function _M.start(ctx)
  waiting[ngx.var.request_id] = ctx
  return ngx.exec(WAITS)
end

--- Gives its context back to the request, in the new location.
function _M.resume()
  local id = ngx.var.request_id
  ngx.ctx.soaig, waiting[id] = waiting[id], nil
end

--- Calls the service. Returns the answer, or nil and why there is none: "method",
-- "stream", "size", "cut", or the status of the error that nginx met.
function _M.call(ctx)
  local method = ngx["HTTP_" .. ngx.req.get_method()]
  if not method then
    return nil, "method"
  end
  ngx.req.read_body()
  local answer = ngx.location.capture(CALLS, {
    method = method, ctx = ngx.ctx, share_all_vars = true, always_forward_body = true,
  })
  local held = ctx.held
  if held.problem then
    return nil, held.problem
  elseif not held.answered then
    return nil, answer.status
  elseif answer.truncated and method ~= ngx.HTTP_HEAD then
    return nil, "cut"
  end
  return { status = answer.status, headers = answer.header, body = answer.body }
end

--- Looks at the start of the answer of the service. `answered` is false when nginx wrote
-- it itself, because the service gave none.
function _M.header_filter(ctx, answered)
  local held, var = ctx.held, ngx.var
  held.answered = answered
  -- The variables of nginx are empty in the request of the client: it called nobody.
  var.soaig_held_upstream = var.upstream_addr
  var.soaig_held_duration = answered and var.upstream_header_time or var.upstream_response_time
  local kind = (ngx.header["Content-Type"] or ""):match("^[^;%s]*"):lower()
  if STREAMS[kind] then
    held.problem = "stream"
  elseif ngx.req.get_method() ~= "HEAD" and (tonumber(ngx.header["Content-Length"]) or 0) > held.max_size then
    held.problem = "size"
  end
  if held.problem then
    return ngx.exit(ngx.ERROR)
  end
end

--- Counts what arrives, and keeps nothing of an answer that is too large.
function _M.body_filter(ctx)
  local held = ctx.held
  held.size = (held.size or 0) + #ngx.arg[1]
  if held.size > held.max_size then
    held.problem = "size"
    ngx.arg[1] = nil
  end
  if ngx.arg[2] then
    ngx.var.soaig_held_duration = ngx.var.upstream_response_time
  end
end

--- Lets the plugins change the answer, then sends it.
function _M.send(ctx, answer)
  for _, change in ipairs(ctx.held.changes) do
    change(answer)
    if ctx.exited then
      return
    end
  end
  ngx.status = answer.status
  for name, value in pairs(answer.headers) do
    if not OF_THE_BODY[name:lower()] then
      ngx.header[name] = value
    end
  end
  -- Without a body, the length is the one that the service would have sent.
  if ngx.req.get_method() ~= "HEAD" and answer.status ~= 204 and answer.status ~= 304 then
    ngx.header["Content-Length"] = #answer.body
  end
  ngx.print(answer.body)
end

return _M
