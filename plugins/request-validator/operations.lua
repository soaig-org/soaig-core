--- The operations of an OpenAPI document, and how to find the one of a request.
local parameters = require "plugins.request-validator.parameters"
local pointer = require "plugins.request-validator.pointer"
local schemas = require "plugins.request-validator.schema"

local _M = {}

local METHODS = { "get", "put", "post", "delete", "options", "head", "patch", "trace" }

-- OpenAPI leaves these headers to the credentials and to the body.
local OTHER_HEADERS = { accept = true, authorization = true, ["content-type"] = true }

local function object(value)
  return type(value) == "table" and value or {}
end

-- paths ---------------------------------------------------------------------

--- Path of the first server, with the default value of its variables.
local function server_path(document)
  local server = object(object(document.servers)[1])
  local address = tostring(server.url or ""):gsub("{([^{}]*)}", function(name)
    return tostring(object(object(server.variables)[name]).default)
  end)
  return address:gsub("^%a[%w+.-]*://[^/]*", ""):gsub("[?#].*$", "")
end

--- The bytes that a path cannot hold, as the gateway writes them.
local function encoded(text)
  return (text:gsub("[%c \128-\255]", function(c)
    return ("%%%02X"):format(c:byte())
  end))
end

local function escaped(text)
  return (encoded(text):gsub("%W", "%%%0"))
end

--- Pattern of a segment such as "{id}" or "{name}.{type}". Adds its names to the list.
-- When another parameter follows, the first one ends where the text between them starts: a
-- pattern that tries every place would be slow on a long path. Nil when nothing is between
-- them.
local function segment_pattern(segment, names)
  local parts, start = {}, 1
  for before, name, stop in segment:gmatch("([^{}]*){([^{}]+)}()") do
    local rest = segment:sub(stop)
    local limit = rest:find("{", 1, true) and rest:sub(1, 1) or ""
    if limit == "{" then
      return nil
    end
    names[#names + 1] = name
    parts[#parts + 1] = escaped(before) .. "([^/" .. escaped(limit) .. "]+)"
    start = stop
  end
  return table.concat(parts) .. escaped(segment:sub(start))
end

--- What puts the paths in order: a fixed text goes before a parameter, from left to right.
local function rank(path)
  return (path:gsub("[^/]+", function(segment)
    return segment:find("^{[^{}]+}$") and "\255" or segment:find("{", 1, true) and "\254" or "0"
  end))
end

local function count_slashes(path)
  local _, count = path:gsub("/", "")
  return count
end

--- Reads a path of the document, or returns nil when it cannot be told from the others.
local function prepare_path(path)
  local names, segments = {}, {}
  for segment in path:gmatch("/([^/]*)") do
    local pattern = segment_pattern(segment, names)
    if not pattern then
      return nil
    end
    segments[#segments + 1] = "/" .. pattern
  end
  return { pattern = "^" .. table.concat(segments) .. "$", names = names, rank = rank(path), path = path }
end

-- operations ----------------------------------------------------------------

--- Follows the references of an object that the operation needs, and notes the one that
-- leads nowhere: the requests of this operation cannot be checked.
local function resolve(document, source, operation)
  local found, missing = pointer.resolve(document, source)
  if missing then
    operation.unreadable = "the reference " .. missing .. " is not in the document"
  end
  return found
end

--- The parameters of the path, then those of the operation, which replace them.
local function merge_parameters(document, owners, prepared)
  local merged, positions = {}, {}
  for _, owner in ipairs(owners) do
    for _, source in ipairs(object(owner.parameters)) do
      local parameter = resolve(document, source, prepared)
      local key = tostring(parameter["in"]) .. " " .. tostring(parameter.name)
      positions[key] = positions[key] or #merged + 1
      merged[positions[key]] = parameter
    end
  end
  return merged
end

local function add_parameters(document, owners, prepared)
  for _, source in ipairs(merge_parameters(document, owners, prepared)) do
    local is_other = source["in"] == "header" and OTHER_HEADERS[tostring(source.name):lower()]
    if type(source.name) == "string" and source["in"] and not is_other then
      table.insert(prepared.parameters, parameters.prepare(document, source))
    end
  end
end

--- Type of a body, in lowercase and without its options.
function _M.media_type(text)
  return text:lower():match("^%s*([^;%s]*)")
end

local function add_body(document, source, prepared)
  local body = resolve(document, source, prepared)
  prepared.body = { is_required = body.required == true, types = {} }
  for name, content in pairs(object(body.content)) do
    prepared.body.types[_M.media_type(name)] = schemas.compile(document, object(content).schema)
  end
end

--- Check of a body of this type, or nil when the operation does not take it. A precise type
-- wins over a range.
function _M.body_check(operation, media_type)
  local types = operation.body.types
  return types[media_type] or types[media_type:gsub("/.*$", "/*")] or types["*/*"]
end

local function prepare_item(document, source, path)
  local item, missing = pointer.resolve(document, source)
  local by_method = {}
  for _, method in ipairs(METHODS) do
    -- Without its description, the path may have any method.
    local operation = missing and {} or item[method]
    if type(operation) == "table" then
      local prepared = { name = method:upper() .. " " .. path, parameters = {} }
      resolve(document, source, prepared)
      add_parameters(document, { item, operation }, prepared)
      add_body(document, operation.requestBody, prepared)
      by_method[method:upper()] = prepared
    end
  end
  -- The answer to HEAD is the one to GET without its body.
  by_method.HEAD = by_method.HEAD or by_method.GET
  return by_method
end

--- Keys that the API expects in the query, which are not parameters.
local function query_keys(document)
  local keys = {}
  for _, source in pairs(object(object(document.components).securitySchemes)) do
    local scheme = pointer.resolve(document, source)
    if scheme["in"] == "query" and scheme.name then
      keys[scheme.name] = true
    end
  end
  return keys
end

--- Prepares the operations of a document. Returns them with the paths left out.
function _M.prepare(document, base_path)
  local base = (base_path or server_path(document)):gsub("/+$", "")
  local prepared, left_out = { by_size = {}, query_keys = query_keys(document) }, {}
  for path, source in pairs(document.paths) do
    local entry = path:sub(1, 1) == "/" and prepare_path(base .. path)
    if entry then
      entry.methods = prepare_item(document, source, path)
      local size = count_slashes(entry.path)
      prepared.by_size[size] = prepared.by_size[size] or {}
      table.insert(prepared.by_size[size], entry)
    elseif path:sub(1, 2) ~= "x-" then
      left_out[#left_out + 1] = path
    end
  end
  for _, entries in pairs(prepared.by_size) do
    table.sort(entries, function(a, b)
      return a.rank < b.rank or a.rank == b.rank and a.path < b.path
    end)
  end
  return prepared, left_out
end

--- Values of the parameters of the path, by name.
local function path_values(entry, captures)
  local texts = {}
  for i, name in ipairs(entry.names) do
    -- A "+" is not a space in a path.
    texts[name] = ngx.unescape_uri((captures[i]:gsub("%+", "%%2B")))
  end
  return texts
end

--- Finds the operation of a request. Returns it with the values of the path, or nil and the
-- methods that this path has, if there is one.
function _M.find(prepared, method, path)
  local allowed
  for _, entry in ipairs(prepared.by_size[count_slashes(path)] or {}) do
    local captures = { path:match(entry.pattern) }
    if captures[1] then
      if entry.methods[method] then
        return entry.methods[method], path_values(entry, captures)
      end
      allowed = allowed or {}
      for name in pairs(entry.methods) do
        allowed[name] = true
      end
    end
  end
  return nil, allowed
end

return _M
