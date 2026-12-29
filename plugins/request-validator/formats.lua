--- The formats of JSON Schema that leave no doubt. The others are not checked.
local soaig = require "soaig"

local DAYS = { 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31 }

local function is_date(text)
  local year, month, day = text:match("^(%d%d%d%d)%-(%d%d)%-(%d%d)$")
  year, month, day = tonumber(year), tonumber(month), tonumber(day)
  if not year or not DAYS[month] or day < 1 or day > DAYS[month] then
    return false
  end
  local is_leap = year % 4 == 0 and (year % 100 ~= 0 or year % 400 == 0)
  return month ~= 2 or day < 29 or is_leap
end

local function is_date_time(text)
  local date, hour, minute, second, zone = text:match("^([%d-]+)[Tt ](%d%d):(%d%d):(%d%d)(.+)$")
  if not date or not is_date(date) or tonumber(hour) > 23 or tonumber(minute) > 59 or tonumber(second) > 60 then
    return false
  end
  zone = zone:gsub("^%.%d+", "")
  return zone:find("^[Zz]$") ~= nil or tonumber(zone:match("^[+-](%d%d):[0-5]%d$") or 24) < 24
end

local function is_uuid(text)
  return #text == 36 and text:find("^%x+%-%x%x%x%x%-%x%x%x%x%-%x%x%x%x%-%x%x%x%x%x%x%x%x%x%x%x%x$") ~= nil
end

--- An address, written with these characters only.
local function is_address(characters)
  return function(text)
    return text:find(characters) ~= nil and soaig.addresses.parse(text) ~= nil
  end
end

return {
  string = {
    ["date"] = is_date,
    ["date-time"] = is_date_time,
    ["uuid"] = is_uuid,
    ["ipv4"] = is_address("^[%d.]+$"),
    ["ipv6"] = is_address("^[%x.]*:[%x:.]+$"),
  },
  number = {
    ["int32"] = function(number) return number >= -2147483648 and number <= 2147483647 end,
  },
}
