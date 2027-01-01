--- Name resolution for upstream hosts.
-- Answers are cached per worker for their TTL. An expired answer is still
-- served while a background timer refreshes it, so DNS latency or an outage of
-- the resolver does not reach requests on known hosts. The requests that need the
-- same unknown name wait for one query.
local file = require "soaig.file"
local lrucache = require "resty.lrucache"
local resolver = require "resty.dns.resolver"
local shared = require "soaig.shared"

local _M = {}

local MIN_TTL = 1
local MAX_TTL = 300
local STALE_SECONDS = 3600
local FAILURE_TTL = 1

local cache = assert(lrucache.new(4096))
local refreshing = {}
-- By host: what the queries that run now belong to, see soaig.shared.
local queries = {}
local settings

local function lines(path)
  return (file.read(path) or ""):gmatch("[^\r\n]+")
end

local function parse_nameserver(text)
  local address = text:match("^%S+")
  if address:find(":", 1, true) then
    return "[" .. address:gsub("%%.*$", "") .. "]"
  end
  return address
end

local function words(text)
  local list = {}
  for word in text:gmatch("%S+") do
    list[#list + 1] = word
  end
  return list
end

local function parse_resolv(path)
  local parsed = { nameservers = {}, search = {}, ndots = 1 }
  for line in lines(path) do
    local key, rest = line:match("^%s*(%a+)%s+(.-)%s*$")
    if key == "nameserver" then
      parsed.nameservers[#parsed.nameservers + 1] = parse_nameserver(rest)
    elseif key == "search" or key == "domain" then
      parsed.search = words(rest)
    elseif key == "options" then
      parsed.ndots = tonumber(rest:match("ndots:(%d+)")) or parsed.ndots
    end
  end
  return parsed
end

local function is_ipv6(address)
  return address:find(":", 1, true) ~= nil
end

local function parse_hosts(path)
  local hosts = {}
  for line in lines(path) do
    local address, names = line:gsub("#.*$", ""):match("^%s*(%S+)%s+(.+)$")
    for _, name in ipairs(address and words(names) or {}) do
      local known = hosts[name]
      -- Prefer IPv4 when a name has both, as for localhost.
      if not known or (is_ipv6(known) and not is_ipv6(address)) then
        hosts[name] = address
      end
    end
  end
  return hosts
end

--- Parses resolv.conf and hosts files.
function _M.parse(resolv_path, hosts_path)
  local parsed = parse_resolv(resolv_path)
  parsed.hosts = parse_hosts(hosts_path)
  return parsed
end

function _M.init(resolv_path, hosts_path)
  settings = _M.parse(resolv_path or "/etc/resolv.conf", hosts_path or "/etc/hosts")
  cache:flush_all()
end

local function is_address(host)
  return host:find("^%d+%.%d+%.%d+%.%d+$") ~= nil or is_ipv6(host)
end

local function candidates(host)
  if host:sub(-1) == "." then
    return { host:sub(1, -2) }
  end
  local _, dots = host:gsub("%.", "")
  local names = {}
  if dots >= settings.ndots then
    names[1] = host
  end
  for _, domain in ipairs(settings.search) do
    names[#names + 1] = host .. "." .. domain
  end
  if dots < settings.ndots then
    names[#names + 1] = host
  end
  return names
end

--- Keeps the addresses of an answer, or returns nil when it holds none.
local function entry_of(answers)
  local addresses, ttl = {}, MAX_TTL
  for _, answer in ipairs(answers) do
    if answer.address then
      addresses[#addresses + 1] = answer.address
      ttl = math.min(ttl, answer.ttl or MAX_TTL)
    end
  end
  if #addresses > 0 then
    return { addresses = addresses, next = 0, ttl = math.max(ttl, MIN_TTL) }
  end
end

--- Asks for one name and one type. Without address, returns nil and a message
-- when the name server failed.
local function ask(name, qtype)
  local client, err = resolver:new({ nameservers = settings.nameservers, retrans = 2, timeout = 1000 })
  if not client then
    return nil, err
  end
  local answers
  answers, err = client:query(name, { qtype = qtype })
  if not answers then
    return nil, err
  end
  return not answers.errcode and entry_of(answers) or nil
end

local function query(host)
  if #settings.nameservers == 0 then
    return nil, "no nameserver configured"
  end
  local last_error = "no address found"
  for _, name in ipairs(candidates(host)) do
    for _, qtype in ipairs({ resolver.TYPE_A, resolver.TYPE_AAAA }) do
      local entry, err = ask(name, qtype)
      if entry then
        return entry
      end
      last_error = err or last_error
    end
  end
  return nil, last_error
end

local function store(host, entry)
  entry.expires = ngx.now() + entry.ttl
  cache:set(host, entry, entry.ttl + STALE_SECONDS)
end

--- Queries DNS and remembers the answer. A failure leaves the known addresses in use.
local function look_up(host)
  local entry, err = query(host)
  if entry then
    store(host, entry)
    return
  end
  local known = cache:get(host)
  if known and known.addresses then
    ngx.log(ngx.WARN, "DNS refresh of ", host, " failed: ", err)
    known.expires = ngx.now() + FAILURE_TTL
  else
    cache:set(host, { failure = err }, FAILURE_TTL)
  end
end

local function look_up_once(host)
  local owner = queries[host] or {}
  queries[host] = owner
  shared.run(owner, look_up, host)
  queries[host] = nil
end

local function refresh(premature, host)
  if not premature then
    look_up_once(host)
  end
  refreshing[host] = nil
end

local function refresh_later(host)
  if refreshing[host] then
    return
  end
  refreshing[host] = true
  if not ngx.timer.at(0, refresh, host) then
    refreshing[host] = nil
  end
end

local function pick(entry)
  local addresses = entry.addresses
  entry.next = entry.next % #addresses + 1
  return addresses[entry.next]
end

--- What is in memory for a name, renewed in the background when it is too old.
local function remembered(host)
  local entry = cache:get(host)
  if entry and entry.addresses and entry.expires < ngx.now() then
    refresh_later(host)
  end
  return entry
end

--- Returns an address from memory only. Safe in phases that cannot yield.
function _M.cached(host)
  if is_address(host) then
    return host
  end
  local address = settings.hosts[host]
  if address then
    return address
  end
  local entry = remembered(host)
  if entry and entry.addresses then
    return pick(entry)
  end
  return nil, entry and entry.failure
end

--- Returns every address of the host that is in memory, or nil.
function _M.addresses(host)
  local address = is_address(host) and host or settings.hosts[host]
  if address then
    return { address }
  end
  local entry = remembered(host)
  return entry and entry.addresses
end

--- The same. A host that is not in memory is looked up in the background, for later.
function _M.known(host)
  local address, failure = _M.cached(host)
  if not address and not failure then
    refresh_later(host)
  end
  return address
end

--- Returns an address of the host, querying DNS when it is not in memory.
function _M.resolve(host)
  local address, failure = _M.cached(host)
  if address or failure then
    return address, failure
  end
  look_up_once(host)
  address, failure = _M.cached(host)
  return address, not address and (failure or "timeout") or nil
end

return _M
