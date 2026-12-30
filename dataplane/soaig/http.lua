--- HTTP client for the calls that the gateway makes on its own.
local dns = require "soaig.dns"
local http = require "resty.http"

local _M = {}

local DEFAULT_TIMEOUT_MS = 5000
local KEEPALIVE_MS = 60000

-- Linux refuses a connection to a Unix socket when too many wait to be accepted, 4096 by
-- default. Each worker opens this many, and its other requests wait for one of them.
local SOCKET_CONNECTIONS = 128
-- Above what a worker can hold: the timeout of the request is the only limit.
local SOCKET_WAITING = 2 ^ 20

local function connect(client, scheme, host, port, name, socket)
  if socket then
    return client:connect({
      host = "unix:" .. socket, pool = "unix:" .. socket,
      pool_size = SOCKET_CONNECTIONS, backlog = SOCKET_WAITING,
    })
  end
  local address, err = dns.resolve(host)
  if not address then
    return nil, "cannot resolve " .. host .. ": " .. err
  end
  return client:connect({
    scheme = scheme,
    host = address,
    port = port,
    ssl_server_name = name,
    ssl_verify = true,
    pool = scheme .. ":" .. host .. ":" .. port .. ":" .. address .. ":" .. name,
  })
end

local function headers_for(scheme, port, name, extra)
  local headers = { Host = name, ["User-Agent"] = "soaig" }
  if port ~= (scheme == "https" and 443 or 80) then
    headers.Host = name .. ":" .. port
  end
  for header, value in pairs(extra or {}) do
    headers[header] = value
  end
  return headers
end

--- Sends the request on an open connection and reads the answer.
local function exchange(client, request, ignore_body)
  local response, err = client:request(request)
  if not response then
    return nil, err
  end
  if ignore_body then
    return { status = response.status, headers = response.headers }
  end
  local body
  body, err = response:read_body()
  if not body then
    return nil, err
  end
  return { status = response.status, headers = response.headers, body = body }
end

--- Sends a request and reads the whole answer.
-- Options:
--   method, headers, body
--   timeout    milliseconds allowed for each step, 5000 by default
--   host       name for the Host header and TLS, when it is not in the address
--   keepalive  false to close the connection
--   ignore_body  true to close the connection without reading the body, which may have
--              no end
--   socket     path of a Unix socket, for a server of this machine: the address then
--              only gives the path and the Host header
-- Returns { status, headers, body }, or nil and a message.
function _M.request(url, options)
  options = options or {}
  local client = http.new()
  local parts, err = client:parse_uri(url)
  if not parts then
    return nil, err
  end
  local scheme, host, port, path = parts[1], parts[2], parts[3], parts[4]
  local name = options.host or host

  client:set_timeout(options.timeout or DEFAULT_TIMEOUT_MS)
  local ok
  ok, err = connect(client, scheme, host, port, name, options.socket)
  if not ok then
    return nil, err
  end
  local response
  response, err = exchange(client, {
    method = options.method or "GET",
    path = path,
    headers = headers_for(scheme, port, name, options.headers),
    body = options.body,
  }, options.ignore_body)
  if response and options.keepalive ~= false and not options.ignore_body then
    client:set_keepalive(KEEPALIVE_MS)
  else
    client:close()
  end
  return response, err
end

--- Whether an answer means that the same document would be refused again.
local function is_refusal(status)
  return status < 500 and status ~= 408 and status ~= 429
end

--- Sends a document. Returns true, or nil, a message, and whether the server refused it.
function _M.post(url, headers, body)
  local response, err = _M.request(url, { method = "POST", headers = headers, body = body })
  if not response then
    return nil, err
  end
  if response.status >= 300 then
    return nil, "status " .. response.status, is_refusal(response.status)
  end
  return true
end

return _M
