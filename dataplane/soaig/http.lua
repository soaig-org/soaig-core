--- HTTP client for the calls that the gateway makes on its own.
local dns = require "soaig.dns"
local http = require "resty.http"

local _M = {}

local KEEPALIVE_MS = 60000

--- Sends a request and reads the whole answer.
-- Options:
--   method, headers, body
--   timeout    milliseconds allowed for each step, 5000 by default
--   host       name for the Host header and TLS, when it is not in the address
--   keepalive  false to close the connection
-- Returns { status, headers, body }, or nil and a message.
function _M.request(url, options)
  options = options or {}
  local client = http.new()
  local parts, err = client:parse_uri(url)
  if not parts then
    return nil, err
  end
  local scheme, host, port, path = parts[1], parts[2], parts[3], parts[4]
  local address
  address, err = dns.resolve(host)
  if not address then
    return nil, "cannot resolve " .. host .. ": " .. err
  end

  local name = options.host or host
  client:set_timeout(options.timeout or 5000)
  local ok
  ok, err = client:connect({
    scheme = scheme,
    host = address,
    port = port,
    ssl_server_name = name,
    ssl_verify = true,
    pool = scheme .. ":" .. host .. ":" .. port .. ":" .. address .. ":" .. name,
  })
  if not ok then
    return nil, err
  end

  local headers = { Host = name, ["User-Agent"] = "soaig" }
  if port ~= (scheme == "https" and 443 or 80) then
    headers.Host = name .. ":" .. port
  end
  for header, value in pairs(options.headers or {}) do
    headers[header] = value
  end
  local response
  response, err = client:request({ method = options.method or "GET", path = path, headers = headers, body = options.body })
  local body
  if response then
    body, err = response:read_body()
  end
  if not body then
    client:close()
    return nil, err
  end
  if options.keepalive == false then
    client:close()
  else
    client:set_keepalive(KEEPALIVE_MS)
  end
  return { status = response.status, headers = response.headers, body = body }
end

--- Sends a document. Returns true, or nil and a message.
function _M.post(url, headers, body)
  local response, err = _M.request(url, { method = "POST", headers = headers, body = body })
  if not response then
    return nil, err
  end
  if response.status >= 300 then
    return nil, "status " .. response.status
  end
  return true
end

return _M
