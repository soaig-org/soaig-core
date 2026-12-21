--- Allows or denies a client according to its address.
local bit = require "bit"
local ffi = require "ffi"
local soaig = require "soaig"

local _M = { name = "ip-restriction", version = "0.1.0", priority = 1900 }

ffi.cdef [[
int inet_pton(int af, const char *src, void *dst);
]]

local AF_INET, AF_INET6 = 2, 10
local MAPPED = ("\0"):rep(10) .. "\255\255"
local buffer = ffi.new("unsigned char[16]")

--- Address in network order: 4 bytes for IPv4, 16 for IPv6.
local function parse(text)
  if ffi.C.inet_pton(AF_INET, text, buffer) == 1 then
    return ffi.string(buffer, 4)
  end
  if ffi.C.inet_pton(AF_INET6, text, buffer) == 1 then
    local bytes = ffi.string(buffer, 16)
    -- ::ffff:192.0.2.1 is the IPv4 address 192.0.2.1.
    return bytes:sub(1, 12) == MAPPED and bytes:sub(13) or bytes
  end
end

local function parse_range(text)
  local address, length = text:match("^([^/]+)/?(%d*)$")
  local bytes = address and parse(address)
  if not bytes then
    return nil, "invalid address " .. text
  end
  local bits = tonumber(length) or #bytes * 8
  local whole = math.floor(bits / 8)
  return { size = #bytes, prefix = bytes:sub(1, whole), whole = whole, rest = bits % 8, last = bytes:byte(whole + 1) }
end

local function contains(range, bytes)
  if #bytes ~= range.size or bytes:sub(1, range.whole) ~= range.prefix then
    return false
  end
  local ignored = 8 - range.rest
  return range.rest == 0
    or bit.rshift(bytes:byte(range.whole + 1), ignored) == bit.rshift(range.last, ignored)
end

local function in_any(ranges, bytes)
  for i = 1, #ranges do
    if contains(ranges[i], bytes) then
      return true
    end
  end
  return false
end

function _M.prepare(config)
  local prepared = {}
  for _, list in ipairs({ "allow", "deny" }) do
    if config[list] then
      prepared[list] = {}
      for i, text in ipairs(config[list]) do
        local range, err = parse_range(text)
        if not range then
          return nil, err
        end
        prepared[list][i] = range
      end
    end
  end
  return prepared
end

function _M.access(conf)
  local address = parse(soaig.request.ip())
  local allowed = address ~= nil
  if allowed and conf.deny then
    allowed = not in_any(conf.deny, address)
  end
  if allowed and conf.allow then
    allowed = in_any(conf.allow, address)
  end
  if not allowed then
    return soaig.response.error(403, "forbidden", "This address cannot use this route.")
  end
end

return _M
