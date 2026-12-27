--- Compiled router.
-- Routes are indexed by host, then by path prefix. Prefixes match on segment
-- boundaries: "/orders" matches "/orders" and "/orders/1", never "/orders-old".
-- A route with path_type "exact" only matches its paths themselves.
-- A lookup costs one table read per path segment, whatever the number of routes.
--
-- Precedence, from strongest to weakest: exact host, longest wildcard host, no
-- host; then exact path; then longest prefix; then priority, number of header conditions, method
-- condition, scheme condition, and name.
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
  if (a.scheme ~= nil) ~= (b.scheme ~= nil) then
    return a.scheme ~= nil
  end
  return a.name < b.name
end

local function new_tree()
  return { paths = {}, depth = 0, exact = nil }
end

local function insert_exact(tree, path, matcher)
  tree.exact = tree.exact or {}
  local list = tree.exact[path] or {}
  tree.exact[path] = list
  list[#list + 1] = matcher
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

--- The only scheme that a route accepts, or nil.
local function only_scheme(schemes)
  return schemes and #schemes == 1 and schemes[1] or nil
end

--- Trees that hold the routes of these hosts, created when needed.
local function trees_of(self, hosts)
  if not hosts or #hosts == 0 then
    return { self.any }
  end
  local trees = {}
  for i, host in ipairs(hosts) do
    host = lower(host)
    local index, key = self.exact, host
    if sub(host, 1, 2) == "*." then
      index, key = self.wildcard, sub(host, 3)
      self.has_wildcard = true
    end
    index[key] = index[key] or new_tree()
    trees[i] = index[key]
  end
  return trees
end

local function add(self, route)
  local headers, header_count = compile_headers(route.headers)
  local methods = set_of(route.methods)
  local trees = trees_of(self, route.hosts)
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
      scheme = only_scheme(route.schemes),
      headers = headers,
      header_count = header_count,
      prefix_length = #prefix,
    }
    for _, tree in ipairs(trees) do
      if route.path_type == "exact" then
        insert_exact(tree, path, matcher)
      else
        insert(tree, prefix, matcher)
      end
    end
  end
end

local function sort_matchers(trees)
  for _, tree in pairs(trees) do
    for _, list in pairs(tree.paths) do
      sort(list, stronger)
    end
    for _, list in pairs(tree.exact or EMPTY) do
      sort(list, stronger)
    end
  end
end

--- Builds a router from the routes of a snapshot.
function _M.new(routes)
  local self = setmetatable({ exact = {}, wildcard = {}, any = new_tree(), has_wildcard = false }, mt)
  for _, route in ipairs(routes) do
    add(self, route)
  end
  sort_matchers(self.exact)
  sort_matchers(self.wildcard)
  sort_matchers({ self.any })
  return self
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

local function first_match(list, method, get_header, get_scheme)
  for i = 1, #list do
    local m = list[i]
    if (not m.methods or m.methods[method])
      and (not m.scheme or m.scheme == get_scheme())
      and (not m.headers or headers_match(m.headers, get_header)) then
      return m
    end
  end
end

local function match_prefix(tree, path, method, get_header, get_scheme)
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
    local m = list and first_match(list, method, get_header, get_scheme)
    if m then
      return m
    end
  end
  local root = paths[""]
  return root and first_match(root, method, get_header, get_scheme)
end

local function match_tree(tree, path, method, get_header, get_scheme)
  local same = tree.exact and tree.exact[path]
  return same and first_match(same, method, get_header, get_scheme)
    or match_prefix(tree, path, method, get_header, get_scheme)
end

--- Finds the route of a request.
-- Returns the route and the length of the matched prefix, or nil.
function _M:match(host, path, method, get_header, get_scheme)
  local m
  if host then
    local tree = self.exact[host]
    m = tree and match_tree(tree, path, method, get_header, get_scheme)
    if not m and self.has_wildcard then
      local dot = find(host, ".", 1, true)
      while dot and not m do
        tree = self.wildcard[sub(host, dot + 1)]
        m = tree and match_tree(tree, path, method, get_header, get_scheme)
        dot = find(host, ".", dot + 1, true)
      end
    end
  end
  m = m or match_tree(self.any, path, method, get_header, get_scheme)
  if m then
    return m.route, m.prefix_length
  end
end

return _M
