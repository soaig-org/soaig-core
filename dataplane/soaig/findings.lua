--- What the plugins found suspicious in the last 24 hours, for the page Security of
-- the portal. As for the activity, each worker counts in its own memory and flushes to
-- the shared dictionaries every second: the request path takes no lock. The counts have
-- a dictionary of their own, so that long details never push them out.
local cjson = require "cjson.safe"

local floor = math.floor

local _M = {}

local FLUSH_SECONDS = 1
local HOUR = 3600
local HOURS = 24
-- The oldest hour is reported until it leaves the period.
local KEEP = (HOURS + 1) * HOUR
-- Requests kept for each route: a scan of one route hides nothing of the others.
local MAX_REQUESTS = 20
-- A request may match many rules, and its client chooses the names of the fields.
local MAX_RULES = 10
local MAX_PATH = 200
-- The agent refuses a status over 3 MiB, which also holds the activity and the budgets.
local MAX_ITEMS = 1000
local MAX_BYTES = 256 * 1024

local counts, countries, rules, requests = {}, {}, {}, {}

--- Text without control characters. PostgreSQL refuses the NUL in a JSON document: a
-- client could stop the reports of the gateway with one.
local function printable(text)
  return (text:gsub("%c", "?"))
end

local function count_rule(prefix, rule)
  local key = prefix .. (rule.id or rule.name)
  local known = rules[key]
  if not known then
    known = { requests = 0 }
    rules[key] = known
  end
  known.requests = known.requests + 1
  known.last = { id = rule.id, name = rule.name, message = rule.message, field = rule.fields[1], last_seen_at = ngx.time() }
end

--- The rules that a request keeps, ready to be stored.
local function describe_rules(matched)
  local described = {}
  for i = 1, math.min(#matched, MAX_RULES) do
    local rule, fields = matched[i], {}
    for j, field in ipairs(rule.fields) do
      fields[j] = printable(field)
    end
    described[i] = { id = rule.id, name = rule.name, message = rule.message, fields = setmetatable(fields, cjson.array_mt) }
  end
  return described
end

--- Adds what a plugin found in a request. Without rules, it is only counted: there is
-- nothing to explain. `entry` holds:
--   route      identifier of the route
--   plugin     identifier of the plugin in the configuration
--   finding    name of the finding, such as "attack"
--   refused    whether the client was refused
--   country    country of the client, as two letters, when a plugin found it
--   score      score of the request
--   rules      what matched: id or name, message and fields
--   request    request_id, method, path, client and consumer
function _M.record(entry)
  local count = table.concat({ entry.route, entry.finding, tostring(entry.refused) }, "|")
  counts[count] = (counts[count] or 0) + 1
  if entry.country then
    local country = count .. "|" .. entry.country
    countries[country] = (countries[country] or 0) + 1
  end
  if not entry.rules then
    return
  end
  local described = describe_rules(entry.rules)
  for _, rule in ipairs(described) do
    count_rule(entry.route .. "|" .. entry.plugin .. "|", rule)
  end
  local request = entry.request
  local latest = requests[entry.route] or { next = 0 }
  requests[entry.route] = latest
  latest[latest.next % MAX_REQUESTS + 1] = {
    at = ngx.time(), plugin_id = entry.plugin, finding = entry.finding, refused = entry.refused, score = entry.score,
    rules = described, request_id = request.request_id, method = request.method, client = request.client,
    country = entry.country, consumer = request.consumer, path = printable(request.path:sub(1, MAX_PATH)),
  }
  latest.next = latest.next + 1
end

local function current_hour()
  return floor(ngx.time() / HOUR)
end

function _M.flush()
  local dict, details = ngx.shared.soaig_findings, ngx.shared.soaig_findings_details
  local hour = current_hour()
  local new_counts, new_countries, new_rules, new_requests = counts, countries, rules, requests
  counts, countries, rules, requests = {}, {}, {}, {}
  -- A full dictionary forgets its oldest values: nothing here is worth an error.
  for key, count in pairs(new_counts) do
    dict:incr("count|" .. hour .. "|" .. key, count, 0, KEEP)
  end
  -- With the details: an attack from the whole world must not push the counts out.
  for key, count in pairs(new_countries) do
    details:incr("country|" .. hour .. "|" .. key, count, 0, KEEP)
  end
  for key, rule in pairs(new_rules) do
    details:incr("rule|" .. hour .. "|" .. key, rule.requests, 0, KEEP)
    details:set("last|" .. key, cjson.encode(rule.last), KEEP)
  end
  for route, latest in pairs(new_requests) do
    for _, request in ipairs(latest) do
      local slot = (details:incr("next|" .. route, 1, 0) or 0) % MAX_REQUESTS
      -- The time comes first, to sort without decoding.
      details:set("request|" .. route .. "|" .. slot, request.at .. "|" .. cjson.encode(request), KEEP)
    end
  end
end

function _M.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, function()
    _M.flush()
  end))
end

--- The first items in this order, up to a limit.
local function first(items, before)
  table.sort(items, before)
  for i = #items, MAX_ITEMS + 1, -1 do
    items[i] = nil
  end
  return items
end

--- Collects the keys of the dictionaries, one function for each kind.
local readers = {}

function readers.count(found, dict, key, rest)
  local hour, route_id, finding, refused = rest:match("^(%d+)|([^|]+)|([^|]+)|(%a+)$")
  local route, count = found.routes[route_id], dict:get(key)
  if route and count and tonumber(hour) > found.oldest then
    found.counts[#found.counts + 1] = {
      workspace = route.workspace, route = route.name, at = hour * HOUR, finding = finding, refused = refused == "true",
      requests = count,
    }
  end
end

--- Adds the hours up in the field of `found` that has this name.
local function sum_of(name)
  return function(found, dict, key, rest)
    local hour, id = rest:match("^(%d+)|(.+)$")
    local count, sums = dict:get(key), found[name]
    if count and tonumber(hour) > found.oldest then
      sums[id] = (sums[id] or 0) + count
    end
  end
end

readers.country = sum_of("countries")
readers.rule = sum_of("rules")

function readers.request(found, dict, key, rest)
  local route = found.routes[rest:match("^[^|]+")]
  local value = route and dict:get(key)
  if value then
    local at, text = value:match("^(%d+)|(.*)$")
    found.requests[#found.requests + 1] = { at = tonumber(at), text = text, route = route }
  end
end

local function by_requests(a, b)
  return a.requests > b.requests
end

--- The countries with the most suspicious requests.
local function describe_countries(found)
  local described = {}
  for id, count in pairs(found.countries) do
    local route_id, finding, refused, country = id:match("^([^|]+)|([^|]+)|(%a+)|(%u%u)$")
    local route = found.routes[route_id]
    if route then
      described[#described + 1] = {
        workspace = route.workspace, route = route.name, country = country, finding = finding, refused = refused == "true",
        requests = count,
      }
    end
  end
  return first(described, by_requests)
end

--- The rules that matched the most requests.
local function describe_counted_rules(found)
  local details, described = ngx.shared.soaig_findings_details, {}
  for key, count in pairs(found.rules) do
    local route_id, plugin = key:match("^([^|]+)|([^|]+)|")
    local route, rule = found.routes[route_id], cjson.decode(details:get("last|" .. key) or "")
    if route and rule then
      rule.workspace, rule.route, rule.plugin_id, rule.requests = route.workspace, route.name, plugin, count
      described[#described + 1] = rule
    end
  end
  return first(described, by_requests)
end

--- The latest requests.
local function describe_requests(found)
  local described, bytes = {}, 0
  for _, item in ipairs(first(found.requests, function(a, b) return a.at > b.at end)) do
    bytes = bytes + #item.text
    if bytes > MAX_BYTES then
      break
    end
    local request = cjson.decode(item.text)
    request.workspace, request.route = item.route.workspace, item.route.name
    described[#described + 1] = request
  end
  return described
end

local function read_all(found, dict)
  for _, key in ipairs(dict:get_keys(0)) do
    local kind, rest = key:match("^(%a+)|(.+)$")
    local read = readers[kind]
    if read then
      read(found, dict, key, rest)
    end
  end
end

function _M.report(snapshot)
  local found = { routes = {}, oldest = current_hour() - HOURS, counts = {}, countries = {}, rules = {}, requests = {} }
  -- A route may have left the configuration since.
  for _, route in ipairs(snapshot and snapshot.routes or {}) do
    found.routes[route.id] = route
  end
  read_all(found, ngx.shared.soaig_findings)
  read_all(found, ngx.shared.soaig_findings_details)
  return {
    counts = setmetatable(first(found.counts, function(a, b) return a.at > b.at end), cjson.array_mt),
    countries = setmetatable(describe_countries(found), cjson.array_mt),
    rules = setmetatable(describe_counted_rules(found), cjson.array_mt),
    requests = setmetatable(describe_requests(found), cjson.array_mt),
  }
end

return _M
