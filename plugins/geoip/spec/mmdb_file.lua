--- Writes small files in the MaxMind DB format, for the tests.
local _M = {}

local TEXT, NUMBER, MAP, ARRAY, BOOLEAN = 2, 6, 7, 11, 14

local function big_endian(value, size)
  local bytes = {}
  for i = size, 1, -1 do
    bytes[i] = string.char(value % 256)
    value = math.floor(value / 256)
  end
  return table.concat(bytes)
end

local function control(kind, size)
  local extra = ""
  if size >= 65821 then
    size, extra = 31, big_endian(size - 65821, 3)
  elseif size >= 285 then
    size, extra = 30, big_endian(size - 285, 2)
  elseif size >= 29 then
    size, extra = 29, string.char(size - 29)
  end
  if kind > 7 then
    return string.char(size, kind - 7) .. extra
  end
  return string.char(kind * 32 + size) .. extra
end

--- Text that _M.encode copies as it is.
function _M.raw(text)
  return { raw = text }
end

--- Pointer to a position in the records, written on that many bytes.
function _M.pointer(target, size)
  local offset = target - ({ 0, 2048, 526336, 0 })[size]
  local high = size < 4 and math.floor(offset / 256 ^ size) or 0
  return _M.raw(string.char(32 + (size - 1) * 8 + high) .. big_endian(offset % 256 ^ size, size))
end

local function encode_table(value)
  if value.raw then
    return value.raw
  end
  local parts, count = {}, 0
  for key, item in pairs(value) do
    parts[#parts + 1] = (value[1] and "" or _M.encode(key)) .. _M.encode(item)
    count = count + 1
  end
  return control(value[1] and ARRAY or MAP, count) .. table.concat(parts)
end

function _M.encode(value)
  if type(value) == "string" then
    return control(TEXT, #value) .. value
  elseif type(value) == "number" then
    return control(NUMBER, 4) .. big_endian(value, 4)
  elseif type(value) == "boolean" then
    return control(BOOLEAN, value and 1 or 0)
  end
  return encode_table(value)
end

local function insert(nodes, prefix, record)
  local node = 1
  for i = 1, #prefix do
    local side = prefix:sub(i, i) == "0" and 1 or 2
    if i == #prefix then
      nodes[node][side] = { record = record }
      return
    end
    if not nodes[node][side] then
      nodes[#nodes + 1] = {}
      nodes[node][side] = #nodes
    end
    node = nodes[node][side]
  end
end

local function encode_node(left, right, record_size)
  if record_size == 28 then
    local shared = math.floor(left / 2 ^ 24) * 16 + math.floor(right / 2 ^ 24)
    return big_endian(left % 2 ^ 24, 3) .. string.char(shared) .. big_endian(right % 2 ^ 24, 3)
  end
  return big_endian(left, record_size / 8) .. big_endian(right, record_size / 8)
end

--- Content of a file. `networks` lists { bits of the prefix, position of its record },
-- and `records` is the encoded text that these positions count from.
function _M.build(networks, records, options)
  options = options or {}
  local record_size = options.record_size or 24
  local nodes = { {} }
  for _, network in ipairs(networks) do
    insert(nodes, network[1], network[2])
  end
  local function value(child)
    if not child then
      return #nodes
    end
    return type(child) == "table" and #nodes + 16 + child.record or child - 1
  end
  local tree = {}
  for i, node in ipairs(nodes) do
    tree[i] = encode_node(value(node[1]), value(node[2]), record_size)
  end
  return table.concat(tree) .. ("\0"):rep(16) .. records .. "\171\205\239MaxMind.com" .. _M.encode({
    node_count = #nodes,
    record_size = options.announced_size or record_size,
    ip_version = options.ip_version or 6,
    build_epoch = options.build_epoch or 1766361600,
  })
end

--- Bits of an address of IPv4 in a database of IPv6.
function _M.ipv4(bits)
  return ("0"):rep(96) .. bits
end

return _M
