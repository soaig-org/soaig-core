--- Requests of the last hour by country, for the map of the portal. Each worker counts
-- in its own memory and shares it every second: the request path takes no lock.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local floor = math.floor

local _M = {}

-- The hour is made of steps, and moves forward by one of them.
local STEP = 600
local STEPS = 6
local KEEP = (STEPS + 1) * STEP
-- The control plane receives this at each report: it must stay small.
local MAX_ITEMS = 2000

local memory = soaig.memory("geoip")
local counts = {}

--- Counts a request of a workspace. `country` is a code of two letters, XX when it is
-- unknown: anything else, which could have no limit, is ignored.
function _M.count(workspace, country)
  if not country:find("^%u%u$") then
    return
  end
  local countries = counts[workspace]
  if not countries then
    countries = {}
    counts[workspace] = countries
  end
  countries[country] = (countries[country] or 0) + 1
end

local function current_step()
  return floor(ngx.time() / STEP)
end

function _M.flush()
  local step = current_step()
  local new_counts = counts
  counts = {}
  for workspace, countries in pairs(new_counts) do
    for country, requests in pairs(countries) do
      memory.add(step .. "|" .. country .. "|" .. workspace, requests, KEEP)
    end
  end
end

--- The countries of each workspace. The ones that sent the most requests come first.
function _M.report()
  local oldest = current_step() - STEPS
  local items, report = {}, {}
  for _, key in ipairs(memory.keys()) do
    local step, country, workspace = key:match("^(%d+)|(%u%u)|(.+)$")
    local requests = tonumber(step) > oldest and memory.get(key)
    if requests then
      local name = country .. "|" .. workspace
      local item = items[name]
      if not item then
        item = { workspace = workspace, country = country, requests = 0 }
        items[name] = item
        report[#report + 1] = item
      end
      item.requests = item.requests + requests
    end
  end
  table.sort(report, function(a, b) return a.requests > b.requests end)
  for i = #report, MAX_ITEMS + 1, -1 do
    report[i] = nil
  end
  return setmetatable(report, cjson.array_mt)
end

return _M
