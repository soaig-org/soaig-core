--- HTTP client for the calls that the gateway makes on its own.
local dns = require "soaig.dns"
local http = require "resty.http"

local _M = {}

local KEEPALIVE_MS = 60000

--- Sends a request and reads the whole answer.
-- Options: method, headers, body, and timeout in milliseconds, for each step.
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

  client:set_timeout(options.timeout or 5000)
  local ok
  ok, err = client:connect({
    scheme = scheme,
    host = address,
    port = port,
    ssl_server_name = host,
    ssl_verify = true,
    pool = scheme .. ":" .. host .. ":" .. port .. ":" .. address,
  })
  if not ok then
    return nil, err
  end

  local headers = { Host = host, ["User-Agent"] = "soaig" }
  if port ~= (scheme == "https" and 443 or 80) then
    headers.Host = host .. ":" .. port
  end
  for name, value in pairs(options.headers or {}) do
    headers[name] = value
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
  client:set_keepalive(KEEPALIVE_MS)
  return { status = response.status, headers = response.headers, body = body }
end

return _M
