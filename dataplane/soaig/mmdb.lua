--- Reads files in the MaxMind DB format, which most publishers of databases of
-- addresses use: https://maxmind.github.io/MaxMind-DB/
-- A binary tree leads from the bits of an address to a record.
local bit = require "bit"

local band, rshift = bit.band, bit.rshift
local byte, sub = string.byte, string.sub

local _M = {}

local METADATA_MARKER = "\171\205\239MaxMind.com"
local METADATA_MAX_SIZE = 128 * 1024
-- Zeros between the tree and the records.
local SEPARATOR = 16
-- Deeper than any real record. It stops the pointers that turn in circles.
local MAX_DEPTH = 32

--- Number written on `size` bytes. It fails after the end of the file.
local function unsigned(content, first, size)
  local value = 0
  for i = first, first + size - 1 do
    value = value * 256 + byte(content, i)
  end
  return value
end

local decode

-- By type of value. Each one returns the value and the position after it.
local readers = {}

local function read_text(section, position, size)
  return sub(section.content, position, position + size - 1), position + size
end

local function read_number(section, position, size)
  return unsigned(section.content, position, size), position + size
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
  local target = high + unsigned(section.content, position, size) + POINTER_OFFSETS[size]
  return (decode(section, section.start + target, depth + 1)), position + size
end

--- Value at a position. `section` holds the content of the file, and the position
-- that the pointers count from.
function decode(section, position, depth)
  if depth > MAX_DEPTH then
    error("a record is too deep")
  end
  local content = section.content
  local control = unsigned(content, position, 1)
  position = position + 1
  local kind = rshift(control, 5)
  if kind == 1 then
    return read_pointer(section, position, control, depth)
  end
  if kind == 0 then
    kind = unsigned(content, position, 1) + 7
    position = position + 1
  end
  local size = band(control, 31)
  if size > 28 then
    local length = size - 28
    size = unsigned(content, position, length) + SIZE_OFFSETS[length]
    position = position + length
  end
  local read = readers[kind] or error("unknown type " .. kind)
  return read(section, position, size, depth)
end

-- Next node, for the bit 0 or 1 of the address, by size of a record in bits.
local children = {
  [24] = function(content, node, side)
    return unsigned(content, node * 6 + side * 3 + 1, 3)
  end,
  [28] = function(content, node, side)
    local first = node * 7 + 1
    local shared = byte(content, first + 3)
    local high = side == 0 and rshift(shared, 4) or band(shared, 15)
    return high * 2 ^ 24 + unsigned(content, first + side * 4, 3)
  end,
  [32] = function(content, node, side)
    return unsigned(content, node * 8 + side * 4 + 1, 4)
  end,
}

local Database = {}
Database.__index = Database

--- Follows the bits of an address from a node, until the tree ends.
local function descend(self, node, address)
  local content, count, child = self.content, self.node_count, self.child
  for i = 1, #address do
    local octet = byte(address, i)
    for shift = 7, 0, -1 do
      if node >= count then
        return node
      end
      node = child(content, node, band(rshift(octet, shift), 1))
    end
  end
  return node
end

--- Identifies the record of an address, of 4 or 16 bytes in network order. Many
-- addresses share one. Returns nil when the database does not know the address.
function Database:find(address)
  local root = self.roots[#address]
  local node = root and descend(self, root, address) or self.node_count
  if node > self.node_count then
    return node
  end
end

--- Content of a record that Database:find returned.
function Database:read(record)
  return (decode(self, self.start + record - self.node_count - SEPARATOR, 0))
end

--- Position after the last marker.
local function metadata_start(content)
  local from, found = math.max(1, #content - METADATA_MAX_SIZE), nil
  repeat
    local _, last = content:find(METADATA_MARKER, from, true)
    found, from = last or found, (last or 0) + 1
  until not last
  return found and found + 1
end

local function parse(content)
  local start = metadata_start(content) or error("not a MaxMind DB file")
  local metadata = decode({ content = content, start = start }, start, 0)
  local child = children[metadata.record_size] or error("unknown size of records")
  local tree_size = metadata.node_count * metadata.record_size / 4
  if tree_size + SEPARATOR >= start then
    error("the file is not complete")
  end
  local self = setmetatable({
    content = content,
    start = tree_size + SEPARATOR + 1,
    node_count = metadata.node_count,
    child = child,
    built_at = metadata.build_epoch,
  }, Database)
  self.roots = metadata.ip_version == 4 and { [4] = 0 }
    -- IPv4 addresses are the ones of IPv6 that start with 96 zeros.
    or { [4] = descend(self, 0, ("\0"):rep(12)), [16] = 0 }
  return self
end

--- Opens a database from the content of its file. Returns nil and a message when
-- it cannot be read. `built_at` is its date, in seconds since 1970.
function _M.open(content)
  local ok, result = pcall(parse, content)
  if not ok then
    return nil, (tostring(result):gsub("^[^ ]+:%d+: ", ""))
  end
  return result
end

return _M
