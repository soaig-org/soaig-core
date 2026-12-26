--- Sends entries to a product that keeps logs, in the form that it expects, with a token
-- read from a file.
local cjson = require "cjson.safe"
local http = require "soaig.http"
local queue = require "soaig.queue"
local secrets = require "soaig.secrets"

local _M = {}
_M.__index = _M

local SOURCE = "soaig"

-- Without a route, only the plugins of this workspace run.
local DEFAULT_WORKSPACE = "default"

--- Splunk reads objects one after the other, each with its envelope. A field `host` of the
-- entry moves there: Splunk counts twice an entry that has it in both places. The entry is
-- copied, because it is encoded again when it is sent again.
local function for_splunk(self, entries)
  local events = {}
  for i, entry in ipairs(entries) do
    local event = {}
    for name, value in pairs(entry) do
      if name ~= "host" then
        event[name] = value
      end
    end
    events[i] = cjson.encode({
      time = self.time_of(entry), host = entry.host, source = SOURCE, sourcetype = self.sourcetype, event = event,
    })
  end
  return table.concat(events, "\n")
end

--- Datadog wants a text in `message`, and reads the fields of the JSON that it finds there.
-- They are under a name of their own: at the top, `status`, `host` and `service` have a
-- meaning for Datadog, which is not the one of a request.
local function for_datadog(self, entries)
  local logs = {}
  for i, entry in ipairs(entries) do
    logs[i] = {
      ddsource = SOURCE, service = SOURCE, timestamp = math.floor(self.time_of(entry) * 1000),
      message = cjson.encode({ [self.attribute] = entry }),
    }
  end
  return cjson.encode(logs)
end

local FORMATS = {
  json = { header = "Authorization", scheme = "Bearer", encode = function(_, entries) return cjson.encode(entries) end },
  splunk = { header = "Authorization", scheme = "Splunk", encode = for_splunk },
  datadog = { header = "DD-API-KEY", scheme = "Bearer", encode = for_datadog },
}

--- What comes before the token in the header.
local function prefix_of(config, format, header)
  local scheme = config.scheme or header:lower() == "authorization" and format.scheme or "none"
  return scheme == "none" and "" or scheme .. " "
end

--- Options:
--   name        plugin that sends the entries
--   config      its configuration: url, format, secret, header_name, scheme, batch_size and
--               flush_interval, and headers, a table, when it has some
--   sourcetype  how Splunk names these entries
--   attribute   field that holds these entries in Datadog
--   time_of     function(entry), returns its time in seconds since 1970
function _M.new(options)
  local config = options.config
  -- A configuration saved before the option existed sends JSON.
  local format = FORMATS[config.format or "json"]
  local self = setmetatable({
    secret = config.secret,
    sourcetype = options.sourcetype,
    attribute = options.attribute,
    time_of = options.time_of,
  }, _M)
  local headers = { ["Content-Type"] = "application/json" }
  for name, value in pairs(config.headers or {}) do
    headers[name] = value
  end
  local header = config.header_name or format.header
  local prefix = prefix_of(config, format, header)
  self.queue = queue.new({
    name = options.name,
    size = config.batch_size,
    interval = config.flush_interval,
    send = function(entries)
      if self.token then
        headers[header] = prefix .. self.token
      end
      return http.post(config.url, headers, format.encode(self, entries))
    end,
  })
  return self
end

--- Adds an entry, from the log phase. Never waits.
function _M:push(entry)
  if self.secret then
    -- Read here: the workspace is only known during a request. The file may have changed.
    local route = ngx.ctx.soaig.route
    self.token = secrets.get(route and route.workspace or DEFAULT_WORKSPACE, self.secret)
  end
  self.queue:push(entry)
end

return _M
