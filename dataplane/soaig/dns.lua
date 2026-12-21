--- Name resolution for upstream hosts.
-- Answers are cached per worker for their TTL. An expired answer is still
-- served while a background timer refreshes it, so DNS latency or an outage of
-- the resolver does not reach requests on known hosts.
local lrucache = require "resty.lrucache"
local resolver = require "resty.dns.resolver"

local _M = {}

local MIN_TTL = 1
local MAX_TTL = 300
local STALE_SECONDS = 3600
local FAILURE_TTL = 1

local cache = assert(lrucache.new(4096))
local refreshing = {}
local settings

local function lines(path)
  local file = io.open(path, "r")
  if not file then
    return function() end
  end
  local content = file:read("*a")
  file:close()
  return content:gmatch("[^\r\n]+")
end

--- Parses resolv.conf and hosts files.
function _M.parse(resolv_path, hosts_path)
  local parsed = { nameservers = {}, search = {}, ndots = 1, hosts = {} }
  for line in lines(resolv_path) do
    local key, rest = line:match("^%s*(%a+)%s+(.-)%s*$")
    if key == "nameserver" then
      local address = rest:match("^%S+")
      if address:find(":", 1, true) then
        address = "[" .. address:gsub("%%.*$", "") .. "]"
      end
      parsed.nameservers[#parsed.nameservers + 1] = address
    elseif key == "search" or key == "domain" then
      parsed.search = {}
      for domain in rest:gmatch("%S+") do
        parsed.search[#parsed.search + 1] = domain
      end
    elseif key == "options" then
      parsed.ndots = tonumber(rest:match("ndots:(%d+)")) or parsed.ndots
    end
  end
  for line in lines(hosts_path) do
    local address, names = line:gsub("#.*$", ""):match("^%s*(%S+)%s+(.+)$")
    if address then
      for name in names:gmatch("%S+") do
        local known = parsed.hosts[name]
        -- Prefer IPv4 when a name has both, as for localhost.
        if not known or (known:find(":", 1, true) and not address:find(":", 1, true)) then
          parsed.hosts[name] = address
        end
      end
    end
  end
  return parsed
end

function _M.init(resolv_path, hosts_path)
  settings = _M.parse(resolv_path or "/etc/resolv.conf", hosts_path or "/etc/hosts")
  cache:flush_all()
end

local function is_address(host)
  return host:find("^%d+%.%d+%.%d+%.%d+$") ~= nil or host:find(":", 1, true) ~= nil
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

local function query(host)
  if #settings.nameservers == 0 then
    return nil, "no nameserver configured"
  end
  local last_error = "no address found"
  for _, name in ipairs(candidates(host)) do
    for _, qtype in ipairs({ resolver.TYPE_A, resolver.TYPE_AAAA }) do
      local client, err = resolver:new({
        nameservers = settings.nameservers,
        retrans = 2,
        timeout = 1000,
      })
      if not client then
        return nil, err
      end
      local answers
      answers, err = client:query(name, { qtype = qtype })
      if not answers then
        last_error = err
      elseif not answers.errcode then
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
    end
  end
  return nil, last_error
end

local function store(host, entry)
  entry.expires = ngx.now() + entry.ttl
  cache:set(host, entry, entry.ttl + STALE_SECONDS)
end

local function refresh(premature, host)
  if not premature then
    local entry, err = query(host)
    if entry then
      store(host, entry)
    else
      ngx.log(ngx.WARN, "DNS refresh of ", host, " failed: ", err)
      local stale = cache:get(host)
      if stale then
        stale.expires = ngx.now() + FAILURE_TTL
      end
    end
  end
  refreshing[host] = nil
end

local function pick(entry)
  local addresses = entry.addresses
  entry.next = entry.next % #addresses + 1
  return addresses[entry.next]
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
  local entry = cache:get(host)
  if entry and entry.addresses then
    if entry.expires < ngx.now() and not refreshing[host] then
      refreshing[host] = true
      if not ngx.timer.at(0, refresh, host) then
        refreshing[host] = nil
      end
    end
    return pick(entry)
  end
  return nil, entry and entry.failure
end

--- Returns an address of the host, querying DNS when it is not in memory.
function _M.resolve(host)
  local address, failure = _M.cached(host)
  if address or failure then
    return address, failure
  end
  local entry, err = query(host)
  if not entry then
    cache:set(host, { failure = err }, FAILURE_TTL)
    return nil, err
  end
  store(host, entry)
  return pick(entry)
end

return _M
