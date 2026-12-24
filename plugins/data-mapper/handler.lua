--- Changes the JSON of the requests and of the answers. The filters run in soaig-mapper,
-- other processes of the gateway: one that loops or crashes only loses its own request.
local soaig = require "soaig"

local _M = { name = "data-mapper", version = "0.1.0", priority = 744 }

local SOCKET = "/tmp/soaig/mapper.sock"
local DURATION = "soaig_data_mapper_duration_seconds"

soaig.metrics.define(DURATION, "histogram", "Time spent waiting for a filter of data-mapper.")

function _M.prepare(config)
  soaig.start_engine("mapper")
  return config
end

-- What each status of the engine means. Without a status, its process ended: the filter
-- took too long or too much memory.
local NOT_JSON = 400
local NO_RESULT = 422

--- Runs a filter. Returns the new document, or nil and the status of the engine.
local function map(conf, direction, document)
  local filter, route = conf[direction].filter, soaig.route.get()
  local started = ngx.now()
  local response, err = soaig.http.request("http://mapper/", {
    socket = SOCKET, method = "POST", timeout = conf.timeout, keepalive = false,
    headers = { ["Soaig-Filter-Size"] = #filter, ["Soaig-Deadline"] = math.ceil(started * 1000) + conf.timeout },
    body = filter .. document,
  })
  soaig.metrics.observe(DURATION, soaig.metrics.labels({
    { "workspace", route.workspace }, { "route", route.name }, { "document", direction },
  }), ngx.now() - started)
  if response and response.status == 200 then
    return response.body
  end
  soaig.log.warn("data-mapper: the ", direction, " was not changed: ", response and response.body or err)
  return nil, response and response.status
end

local function unavailable()
  return soaig.response.error(503, "mapping_unavailable", "The gateway cannot transform this data now.")
end

local function map_request(conf)
  local size = soaig.request.body_size()
  if not size or size > conf.max_body_size then
    return soaig.response.error(413, "request_too_large", "The request body is too large to be transformed.")
  end
  local body = soaig.request.body()
  if not body then
    -- There is none, or the gateway is about to refuse it.
    return
  end
  local result, status = map(conf, "request", body)
  if result then
    soaig.request.set_body(result)
    return soaig.request.set_header("Content-Type", "application/json")
  elseif status == NOT_JSON then
    return soaig.response.error(400, "invalid_json", "The request body is not valid JSON.")
  elseif status == NO_RESULT then
    return soaig.response.error(422, "mapping_failed", "The request body does not have the expected content.")
  end
  return unavailable()
end

--- Never sends the document of the service when it could not be changed: the filter may
-- be there to hide a part of it.
local function map_response(conf, answer)
  if answer.status < 200 or answer.status > 299 or answer.body == "" then
    return
  end
  local result, status = map(conf, "response", answer.body)
  if not result then
    if status == NOT_JSON or status == NO_RESULT then
      return soaig.response.error(502, "mapping_failed", "The answer of the service cannot be transformed.")
    end
    return unavailable()
  end
  answer.body = result
  answer.headers["Content-Type"] = "application/json"
  -- They describe the document of the service.
  for _, name in ipairs({ "ETag", "Last-Modified", "Accept-Ranges", "Content-MD5", "Digest" }) do
    answer.headers[name] = nil
  end
end

function _M.access(conf)
  if conf.response then
    soaig.response.hold(function(answer)
      return map_response(conf, answer)
    end, conf.max_body_size)
  end
  if conf.request then
    return map_request(conf)
  end
end

return _M
