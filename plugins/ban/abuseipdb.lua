--- Client of AbuseIPDB, a public list of the addresses that attack.
-- https://docs.abuseipdb.com
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = {}

local URL = "https://api.abuseipdb.com/api/v2/"
-- After a failure, unless the answer says how long to wait: the quota is by day.
local PAUSE_SECONDS = 60
local MAX_RULES = 10

local SQL_INJECTION, BAD_BOT, WEB_ATTACK = 16, 19, 21

-- What the rules of OWASP look for, by the first three digits of their number.
local KINDS = {
  ["913"] = { "scanner", BAD_BOT },
  ["930"] = { "access to local files" },
  ["931"] = { "inclusion of remote files" },
  ["932"] = { "command injection" },
  ["933"] = { "PHP injection" },
  ["934"] = { "code injection" },
  ["941"] = { "cross-site scripting" },
  ["942"] = { "SQL injection", SQL_INJECTION },
  ["943"] = { "session fixation" },
  ["944"] = { "Java attack" },
}

-- When each operation may be called again, by operation and key.
local paused = {}

--- Stops the calls for a while after this answer. Returns why.
local function pause(account, response, err)
  local wait = response and tonumber(response.headers["Retry-After"]) or PAUSE_SECONDS
  paused[account] = ngx.time() + wait
  return err or "status " .. response.status
end

--- Calls an operation. Returns the answer, or nil and a message.
local function call(operation, query, key, options)
  local account = operation .. "\0" .. key
  if (paused[account] or 0) > ngx.time() then
    return nil, "no call before " .. ngx.http_time(paused[account]) .. ", after a failure"
  end
  options.headers = { Key = key, Accept = "application/json", ["Content-Type"] = options.type }
  local response, err = soaig.http.request(URL .. operation .. query, options)
  if response and response.status == 200 then
    return response
  end
  -- The quota of the day comes with a delay. Without one, this address was reported
  -- less than 15 minutes ago, which is no failure.
  if response and response.status == 429 and not response.headers["Retry-After"] then
    return response
  end
  return nil, pause(account, response, err)
end

--- How sure AbuseIPDB is that an address attacks, from 0 to 100, or nil and a message.
function _M.score(key, ip)
  local response, err = call("check", "?" .. ngx.encode_args({ ipAddress = ip }), key, {})
  if not response then
    return nil, err
  end
  local document = cjson.decode(response.body)
  local score = type(document) == "table" and type(document.data) == "table" and document.data.abuseConfidenceScore
  if type(score) ~= "number" then
    return nil, "the answer has no score"
  end
  return score
end

--- Categories and names of an attack. Everybody can read them: they only come from the
-- rules of OWASP, never from the request, nor from the rules of the administrator.
local function describe(rules)
  local categories, names, seen = { WEB_ATTACK }, {}, {}
  for _, rule in ipairs(rules) do
    local kind = rule.id and KINDS[tostring(rule.id):sub(1, 3)]
    if kind and #names < MAX_RULES then
      names[#names + 1] = kind[1] .. " (rule " .. rule.id .. ")"
      if kind[2] and not seen[kind[2]] then
        seen[kind[2]] = true
        categories[#categories + 1] = kind[2]
      end
    end
  end
  return table.concat(categories, ","), table.concat(names, ", ")
end

--- Reports an attack. Returns true, or nil and a message.
function _M.report(key, ip, attack)
  local categories, names = describe(attack.rules)
  local comment = ("Web application firewall: %d attacks in %d seconds."):format(attack.count, attack.period)
  if names ~= "" then
    comment = comment .. " Last one: " .. names .. "."
  end
  local response, err = call("report", "", key, {
    method = "POST", type = "application/x-www-form-urlencoded",
    body = ngx.encode_args({ ip = ip, categories = categories, comment = comment }),
  })
  return response and true, err
end

return _M
