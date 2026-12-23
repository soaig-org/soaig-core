--- IPv4 and IPv6 addresses, and ranges of them. An address is a string of bytes in
-- network order: 4 for IPv4, 16 for IPv6.
local bit = require "bit"
local ffi = require "ffi"

local _M = {}

ffi.cdef [[
int inet_pton(int af, const char *src, void *dst);
const char *inet_ntop(int af, const void *src, char *dst, unsigned int size);
]]

local AF_INET, AF_INET6 = 2, 10
local MAPPED = ("\0"):rep(10) .. "\255\255"
local TEXT_SIZE = 46
local bytes_buffer = ffi.new("unsigned char[16]")
local text_buffer = ffi.new("char[?]", TEXT_SIZE)

--- Reads an address. Returns nil when the text is not one.
function _M.parse(text)
  if ffi.C.inet_pton(AF_INET, text, bytes_buffer) == 1 then
    return ffi.string(bytes_buffer, 4)
  end
  if ffi.C.inet_pton(AF_INET6, text, bytes_buffer) == 1 then
    local bytes = ffi.string(bytes_buffer, 16)
    -- ::ffff:192.0.2.1 is the IPv4 address 192.0.2.1.
    return bytes:sub(1, 12) == MAPPED and bytes:sub(13) or bytes
  end
end

local function parse_range(text)
  local address, length = text:match("^([^/]+)/?(%d*)$")
  local bytes = address and _M.parse(address)
  if not bytes then
    return nil, "invalid address " .. text
  end
  local bits = tonumber(length) or #bytes * 8
  local whole = math.floor(bits / 8)
  return { size = #bytes, prefix = bytes:sub(1, whole), whole = whole, rest = bits % 8, last = bytes:byte(whole + 1) }
end

--- Reads a list of addresses and ranges, such as 192.0.2.7 or 10.0.0.0/8. Returns
-- nil and a message when one is not valid.
function _M.ranges(list)
  local ranges = {}
  for i, text in ipairs(list) do
    local range, err = parse_range(text)
    if not range then
      return nil, err
    end
    ranges[i] = range
  end
  return ranges
end

local function contains(range, bytes)
  if #bytes ~= range.size or bytes:sub(1, range.whole) ~= range.prefix then
    return false
  end
  local ignored = 8 - range.rest
  return range.rest == 0
    or bit.rshift(bytes:byte(range.whole + 1), ignored) == bit.rshift(range.last, ignored)
end

--- Tells whether an address is in one of the ranges.
function _M.within(ranges, bytes)
  for i = 1, #ranges do
    if contains(ranges[i], bytes) then
      return true
    end
  end
  return false
end

local RESERVED = assert(_M.ranges({
  "0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
  "224.0.0.0/3",
}))
local GLOBAL = assert(_M.ranges({ "2000::/3" }))

--- Tells whether an address can be the one of a client on the internet.
function _M.is_public(bytes)
  if #bytes == 4 then
    return not _M.within(RESERVED, bytes)
  end
  return _M.within(GLOBAL, bytes)
end

--- Name of what one client holds: its address in IPv4, and in IPv6 the network of 64
-- bits, where it can change its address at will.
function _M.holder(bytes)
  if #bytes == 4 then
    return ("%d.%d.%d.%d"):format(bytes:byte(1, 4))
  end
  ffi.copy(bytes_buffer, bytes:sub(1, 8) .. ("\0"):rep(8), 16)
  return ffi.string(ffi.C.inet_ntop(AF_INET6, bytes_buffer, text_buffer, TEXT_SIZE)) .. "/64"
end

return _M
