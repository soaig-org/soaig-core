--- Detects and blocks attacks in the requests. The rules run in soaig-waf, another
-- process of the gateway: they take milliseconds of computing, during which nginx
-- would serve nobody.
local cjson = require "cjson.safe"
local soaig = require "soaig"

local _M = { name = "waf", version = "0.2.0", priority = 870 }

local SOCKET = "/tmp/soaig/waf.sock"
local START = "/tmp/soaig/waf.start"
local REQUESTS = "soaig_waf_requests_total"
local DURATION = "soaig_waf_duration_seconds"

soaig.metrics.define(REQUESTS, "counter", "Requests inspected by the WAF, by finding.")
soaig.metrics.define(DURATION, "histogram", "Time spent waiting for the WAF.")

--- The list, or nil when it is empty: Lua would write it as an object in JSON.
local function list(values)
  return values[1] and values or nil
end

--- Asks the entrypoint of the gateway to start the engine. The pipe is gone once it
-- has started. Opened for reading too, so that it never waits for a reader.
local function start_engine()
  local pipe = io.open(START, "r+")
  if pipe then
    pipe:write("\n")
    pipe:close()
  end
end

function _M.prepare(config)
  start_engine()
  config.settings = cjson.encode({
    paranoia_level = config.paranoia_level,
    threshold = config.threshold,
    exceptions = list(config.exceptions),
    rules = list(config.rules),
    timeout = config.timeout,
  })
  return config
end

--- Body to inspect, or nil when it is too large.
local function readable_body(conf)
  local size = soaig.request.body_size()
  if size == 0 then
    return ""
  end
  if not size or size > conf.max_body_size then
    return nil
  end
  return (soaig.request.body())
end

--- The request as the client sent it, in the format of soaig-waf.
local function message(body)
  local lines = { soaig.request.line() }
  for name, value in pairs(soaig.request.headers()) do
    for _, item in ipairs(type(value) == "table" and value or { value }) do
      lines[#lines + 1] = name .. ": " .. item
    end
  end
  return table.concat(lines, "\n") .. "\n\n" .. body
end

--- Verdict of the engine, or nil and a message.
local function inspect(conf, labels, body)
  local started = ngx.now()
  -- The rules of the administrator read the path that chose the route.
  local headers = { ["Soaig-Settings"] = conf.settings, ["Soaig-Path"] = soaig.request.path() }
  local response, err = soaig.http.request("http://waf/", {
    socket = SOCKET, method = "POST", headers = headers, body = message(body), timeout = conf.timeout,
  })
  soaig.metrics.observe(DURATION, labels, ngx.now() - started)
  if not response then
    return nil, err
  end
  if response.status ~= 200 then
    return nil, response.body
  end
  return cjson.decode(response.body)
end

--- Tells the metrics, the portal and the logs what was found. The last two never hold a
-- value sent by the client.
local function report(conf, labels, finding, refused, verdict)
  soaig.metrics.inc(REQUESTS, labels .. ',finding="' .. (finding or "none") .. '",refused="' .. tostring(refused) .. '"')
  if not finding then
    return
  end
  if not verdict then
    return soaig.findings.record(conf, { finding = finding, refused = refused })
  end
  local entry = { finding = finding, refused = refused, score = verdict.score, rules = list(verdict.rules) }
  soaig.findings.record(conf, entry)
  soaig.request.annotate("waf", entry)
  local request = soaig.request.summary()
  soaig.log.warn("waf: ", cjson.encode({
    request_id = request.request_id, workspace = request.workspace, route = request.route, waf = entry,
  }))
end

local REFUSALS = {
  attack = { 403, "request_blocked", "The request looks like an attack." },
  unreadable = { 400, "bad_request", "The request body cannot be read." },
  incomplete = { 413, "request_too_large", "The request body is too large to be inspected." },
  failed = { 503, "waf_unavailable", "The gateway cannot check this request now." },
}

--- What the engine found, as a key of REFUSALS, or nil.
local function finding_of(verdict)
  if verdict.status ~= 0 then
    return verdict.status == 400 and "unreadable" or "attack"
  end
  return verdict.incomplete and "incomplete" or nil
end

--- Tells whether the route refuses a request with this finding.
local function refuses(conf, finding)
  if conf.mode ~= "block" then
    return false
  end
  if finding == "incomplete" then
    return conf.on_large_body == "refuse"
  end
  return finding ~= "failed" or conf.on_failure == "refuse"
end

function _M.access(conf)
  local route = soaig.route.get()
  local labels = soaig.metrics.labels({ { "workspace", route.workspace }, { "route", route.name } })
  local body = readable_body(conf)
  local verdict, err = inspect(conf, labels, body or "")
  local finding = "failed"
  if verdict then
    verdict.incomplete = verdict.incomplete or not body
    finding = finding_of(verdict)
  else
    soaig.log.error("waf: the request was not inspected: ", err)
  end
  local refused = finding ~= nil and refuses(conf, finding)
  report(conf, labels, finding, refused, verdict)
  if refused then
    return soaig.response.error(unpack(REFUSALS[finding]))
  end
end

return _M
