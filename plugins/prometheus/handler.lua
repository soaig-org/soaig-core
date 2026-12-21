--- Request counters and latency histograms, by service and route.
-- They are exposed on the /metrics endpoint of the status port.
local soaig = require "soaig"

local _M = { name = "prometheus", version = "0.1.0", priority = 10 }

local metrics = soaig.metrics

metrics.define("soaig_http_requests_total", "counter", "Requests by route and status.")
metrics.define("soaig_http_request_duration_seconds", "histogram", "Total time to serve a request.")
metrics.define("soaig_http_upstream_duration_seconds", "histogram", "Time spent waiting for the upstream.")

local function labels_of(conf)
  local route = soaig.route.get()
  if not route then
    return { { "workspace", "" }, { "service", "" }, { "route", "" } }
  end
  local labels = {
    { "workspace", route.workspace },
    { "service", soaig.service.get().name },
    { "route", route.name },
  }
  if conf.per_consumer then
    local consumer = soaig.consumer.get()
    labels[4] = { "consumer", consumer and consumer.name or "" }
  end
  return labels
end

--- Sums "0.010, 0.020 : 0.005", one value per attempt.
local function total_time(value)
  local total
  for number in (value or ""):gmatch("[%d.]+") do
    total = (total or 0) + tonumber(number)
  end
  return total
end

function _M.log(conf)
  local labels = labels_of(conf)
  local base = metrics.labels(labels)
  metrics.inc("soaig_http_requests_total", base .. ',status="' .. ngx.status .. '"')
  metrics.observe("soaig_http_request_duration_seconds", base, tonumber(ngx.var.request_time) or 0)
  local upstream = total_time(ngx.var.upstream_response_time)
  if upstream then
    metrics.observe("soaig_http_upstream_duration_seconds", base, upstream)
  end
end

return _M
