--- Reads files in the MaxMind DB format, which most publishers of databases of
-- addresses use: https://maxmind.github.io/MaxMind-DB/
-- A binary tree leads from the bits of an address to a record.
local bit = require "bit"
local ffi = require "ffi"

local band, rshift = bit.band, bit.rshift
local byte = string.byte

local _M = {}

local METADATA_MARKER = "\171\205\239MaxMind.com"
local METADATA_MAX_SIZE = 128 * 1024
-- Zeros between the tree and the records.
local SEPARATOR = 16
-- Deeper than any real record. It stops the pointers that turn in circles.
local MAX_DEPTH = 32

--- Number written on `size` bytes. The caller knows that they are in the file.
-- Positions count from 0.
local function unsigned(bytes, first, size)
  local value = 0
  for i = first, first + size - 1 do
    value = value * 256 + bytes[i]
  end
  return value
end

--- Fails when a value goes after the end of the file.
local function check_end(section, position, size)
  if position + size > section.size then
    error("a record goes after the end of the file")
  end
end

local function checked_unsigned(section, position, size)
  check_end(section, position, size)
  return unsigned(section.bytes, position, size)
end

local decode

-- By type of value. Each one returns the value and the position after it.
local readers = {}

local function read_text(section, position, size)
  check_end(section, position, size)
  return ffi.string(section.bytes + position, size), position + size
end

local function read_number(section, position, size)
  return checked_unsigned(section, position, size), position + size
end

readers[2] = read_text
readers[3] = read_text -- double, that no field used here has
readers[4] = read_text
readers[5] = read_number
readers[6] = read_number
readers[8] = read_number
readers[9] = read_number
readers[10] = read_number
readers[15] = read_text -- float, the same

readers[7] = function(section, position, size, depth)
  local map = {}
  for _ = 1, size do
    local key
    key, position = decode(section, position, depth + 1)
    map[key], position = decode(section, position, depth + 1)
  end
  return map, position
end

readers[11] = function(section, position, size, depth)
  local array = {}
  for i = 1, size do
    array[i], position = decode(section, position, depth + 1)
  end
  return array, position
end

readers[14] = function(_, position, size)
  return size == 1, position
end

-- What to add to the number that follows, by how many bytes it takes.
local SIZE_OFFSETS = { 29, 285, 65821 }
local POINTER_OFFSETS = { 0, 2048, 526336, 0 }

local function read_pointer(section, position, control, depth)
  local size = rshift(band(control, 0x18), 3) + 1
  local high = size < 4 and band(control, 7) * 256 ^ size or 0
  local target = high + checked_unsigned(section, position, size) + POINTER_OFFSETS[size]
  return (decode(section, section.start + target, depth + 1)), position + size
end

--- Value at a position. `section` holds the bytes of the file, their count, and
-- the position that the pointers count from.
function decode(section, position, depth)
  if depth > MAX_DEPTH then
    error("a record is too deep")
  end
  local control = checked_unsigned(section, position, 1)
  position = position + 1
  local kind = rshift(control, 5)
  if kind == 1 then
    return read_pointer(section, position, control, depth)
  end
  if kind == 0 then
    kind = checked_unsigned(section, position, 1) + 7
    position = position + 1
  end
  local size = band(control, 31)
  if size > 28 then
    local length = size - 28
    size = checked_unsigned(section, position, length) + SIZE_OFFSETS[length]
    position = position + length
  end
  local read = readers[kind] or error("unknown type " .. kind)
  return read(section, position, size, depth)
end

-- Next node, for the bit 0 or 1 of the address, by size of a record in bits. The
-- whole tree is in the file: `parse` checked it.
local children = {
  [24] = function(bytes, node, side)
    return unsigned(bytes, node * 6 + side * 3, 3)
  end,
  [28] = function(bytes, node, side)
    local first = node * 7
    local shared = bytes[first + 3]
    local high = side == 0 and rshift(shared, 4) or band(shared, 15)
    return high * 2 ^ 24 + unsigned(bytes, first + side * 4, 3)
  end,
  [32] = function(bytes, node, side)
    return unsigned(bytes, node * 8 + side * 4, 4)
  end,
}

local Database = {}
Database.__index = Database

--- Follows the bits of an address from a node, until the tree ends. `first` is the
-- first byte to read.
local function descend(self, node, address, first)
  local bytes, count, child = self.bytes, self.node_count, self.child
  for i = first, #address do
    local octet = byte(address, i)
    for shift = 7, 0, -1 do
      if node >= count then
        return node
      end
      node = child(bytes, node, band(rshift(octet, shift), 1))
    end
  end
  return node
end

-- How many values the first two bytes of an IPv4 address have.
local PREFIXES = 65536

--- Writes the node that `size` prefixes lead to, from the prefix `from`. Half of them
-- follow each child of a node.
local function fill_index(self, index, node, from, size)
  if size == 1 or node >= self.node_count then
    for prefix = from, from + size - 1 do
      index[prefix] = node
    end
    return
  end
  local half = size / 2
  fill_index(self, index, self.child(self.bytes, node, 0), from, half)
  fill_index(self, index, self.child(self.bytes, node, 1), from + half, half)
end

--- Node of each start of an IPv4 address. Most addresses end there: a search then
-- reads a number, rather than a node for each bit.
local function index_ipv4(self, root)
  local index = ffi.new("uint32_t[?]", PREFIXES)
  fill_index(self, index, root, 0, PREFIXES)
  return index
end

--- Last node of an address, or nil when the database has no address of this size.
local function last_node(self, address)
  if #address == 4 then
    local first, second = byte(address, 1, 2)
    return descend(self, self.ipv4[first * 256 + second], address, 3)
  end
  return #address == 16 and self.has_ipv6 and descend(self, 0, address, 1) or nil
end

--- Identifies the record of an address, of 4 or 16 bytes in network order. Many
-- addresses share one. Returns nil when the database does not know the address.
function Database:find(address)
  local node = last_node(self, address)
  if node and node > self.node_count then
    return node
  end
end

--- Content of a record that Database:find returned.
function Database:read(record)
  return (decode(self, self.start + record - self.node_count - SEPARATOR, 0))
end

--- Position after the last marker.
local function metadata_start(bytes, size)
  local tail_size = math.min(size, METADATA_MAX_SIZE)
  local tail = ffi.string(bytes + size - tail_size, tail_size)
  local from, found = 1, nil
  repeat
    local _, last = tail:find(METADATA_MARKER, from, true)
    found, from = last or found, (last or 0) + 1
  until not last
  return found and size - tail_size + found
end

local function parse(buffer, size)
  local bytes = ffi.cast("const uint8_t *", buffer)
  local start = metadata_start(bytes, size) or error("not a MaxMind DB file")
  local metadata = decode({ bytes = bytes, size = size, start = start }, start, 0)
  local child = children[metadata.record_size] or error("unknown size of records")
  local tree_size = metadata.node_count * metadata.record_size / 4
  if tree_size + SEPARATOR >= start then
    error("the file is not complete")
  end
  local self = setmetatable({
    buffer = buffer, -- keeps the bytes in memory
    bytes = bytes,
    size = size,
    start = tree_size + SEPARATOR,
    node_count = metadata.node_count,
    child = child,
    built_at = metadata.build_epoch,
  }, Database)
  self.has_ipv6 = metadata.ip_version ~= 4
  -- IPv4 addresses are the ones of IPv6 that start with 96 zeros.
  self.ipv4 = index_ipv4(self, self.has_ipv6 and descend(self, 0, ("\0"):rep(12), 1) or 0)
  return self
end

--- Opens a database from the bytes of its file and their count. Returns nil and a message when
-- it cannot be read. `built_at` is its date, in seconds since 1970.
function _M.open(buffer, size)
  local ok, result = pcall(parse, buffer, size)
  if not ok then
    return nil, (tostring(result):gsub("^[^ ]+:%d+: ", ""))
  end
  return result
end

return _M
