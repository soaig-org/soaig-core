--- Compiled router.
-- Routes are indexed by host, then by path prefix. Prefixes match on segment
-- boundaries: "/orders" matches "/orders" and "/orders/1", never "/orders-old".
-- A lookup costs one table read per path segment, whatever the number of routes.
--
-- Precedence, from strongest to weakest: exact host, longest wildcard host, no
-- host; then longest path; then priority, number of header conditions, method
-- condition, and name.
local find = string.find
local lower = string.lower
local sub = string.sub
local sort = table.sort

local _M = {}
local mt = { __index = _M }

local EMPTY = {}
-- Reused for every lookup: a match never yields.
local ends = {}

local function set_of(list, transform)
  if not list or #list == 0 then
    return nil
  end
  local set = {}
  for _, value in ipairs(list) do
    set[transform and transform(value) or value] = true
  end
  return set
end

local function normalize_prefix(path)
  if sub(path, -1) == "/" then
    return sub(path, 1, -2)
  end
  return path
end

local function depth_of(path)
  local _, count = path:gsub("/", "")
  return count
end

local function stronger(a, b)
  if a.priority ~= b.priority then
    return a.priority > b.priority
  end
  if a.header_count ~= b.header_count then
    return a.header_count > b.header_count
  end
  if (a.methods ~= nil) ~= (b.methods ~= nil) then
    return a.methods ~= nil
  end
  return a.name < b.name
end

local function new_tree()
  return { paths = {}, depth = 0 }
end

local function insert(tree, prefix, matcher)
  local list = tree.paths[prefix]
  if not list then
    list = {}
    tree.paths[prefix] = list
    local depth = depth_of(prefix)
    if depth > tree.depth then
      tree.depth = depth
    end
  end
  list[#list + 1] = matcher
end

local function compile_headers(headers)
  local compiled, count = {}, 0
  for name, values in pairs(headers or EMPTY) do
    count = count + 1
    compiled[count] = { name = lower(name), values = set_of(values) }
  end
  return count > 0 and compiled or nil, count
end

--- Builds a router from the routes of a snapshot.
function _M.new(routes)
  local self = { exact = {}, wildcard = {}, any = new_tree(), has_wildcard = false }

  for _, route in ipairs(routes) do
    local headers, header_count = compile_headers(route.headers)
    local methods = set_of(route.methods)
    local trees = {}
    for _, host in ipairs(route.hosts or EMPTY) do
      host = lower(host)
      local index, key = self.exact, host
      if sub(host, 1, 2) == "*." then
        index, key = self.wildcard, sub(host, 3)
        self.has_wildcard = true
      end
      index[key] = index[key] or new_tree()
      trees[#trees + 1] = index[key]
    end
    if #trees == 0 then
      trees[1] = self.any
    end

    local paths = route.paths
    if not paths or #paths == 0 then
      paths = { "/" }
    end
    for _, path in ipairs(paths) do
      local prefix = normalize_prefix(path)
      local matcher = {
        route = route,
        name = route.name,
        priority = route.priority or 0,
        methods = methods,
        headers = headers,
        header_count = header_count,
        prefix_length = #prefix,
      }
      for _, tree in ipairs(trees) do
        insert(tree, prefix, matcher)
      end
    end
  end

  for _, trees in ipairs({ self.exact, self.wildcard, { self.any } }) do
    for _, tree in pairs(trees) do
      for _, list in pairs(tree.paths) do
        sort(list, stronger)
      end
    end
  end
  return setmetatable(self, mt)
end

local function headers_match(conditions, get_header)
  for i = 1, #conditions do
    local condition = conditions[i]
    local value = get_header(condition.name)
    if not value or not condition.values[value] then
      return false
    end
  end
  return true
end

local function first_match(list, method, get_header)
  for i = 1, #list do
    local m = list[i]
    if (not m.methods or m.methods[method])
      and (not m.headers or headers_match(m.headers, get_header)) then
      return m
    end
  end
end

local function match_tree(tree, path, method, get_header)
  local paths = tree.paths
  local n, position, depth = 0, 1, tree.depth
  while n < depth do
    local slash = find(path, "/", position + 1, true)
    n = n + 1
    ends[n] = slash and slash - 1 or #path
    if not slash then
      break
    end
    position = slash
  end
  for i = n, 1, -1 do
    local list = paths[sub(path, 1, ends[i])]
    local m = list and first_match(list, method, get_header)
    if m then
      return m
    end
  end
  local root = paths[""]
  return root and first_match(root, method, get_header)
end

--- Finds the route of a request.
-- Returns the route and the length of the matched prefix, or nil.
function _M:match(host, path, method, get_header)
  local m
  if host then
    local tree = self.exact[host]
    m = tree and match_tree(tree, path, method, get_header)
    if not m and self.has_wildcard then
      local dot = find(host, ".", 1, true)
      while dot and not m do
        tree = self.wildcard[sub(host, dot + 1)]
        m = tree and match_tree(tree, path, method, get_header)
        dot = find(host, ".", dot + 1, true)
      end
    end
  end
  m = m or match_tree(self.any, path, method, get_header)
  if m then
    return m.route, m.prefix_length
  end
end

return _M
