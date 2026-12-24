--- Request counters and latency histograms, by service and route.
-- They are exposed on the /metrics endpoint of the status port.
local soaig = require "soaig"

local _M = { name = "prometheus", version = "0.3.0", priority = 10 }

local metrics = soaig.metrics

metrics.define("soaig_http_requests_total", "counter", "Requests by route and status.")
metrics.define("soaig_http_request_duration_seconds", "histogram", "Total time to serve a request.")
metrics.define("soaig_http_upstream_duration_seconds", "histogram", "Time spent waiting for the upstream.")
metrics.define("soaig_http_fallbacks_total", "counter", "Failures of a service that another one replaced, by status.")
metrics.define("soaig_llm_tokens_total", "counter", "Tokens by model. The cached_input and cache_write are parts of the input.")
metrics.define("soaig_llm_first_chunk_seconds", "histogram", "Time before the first part of a stream of a model.")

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

--- Counts the services that failed before the one that the other metrics name.
local function log_failures()
  local route = soaig.route.get()
  for _, failure in ipairs(soaig.request.failures() or {}) do
    metrics.inc("soaig_http_fallbacks_total", metrics.labels({
      { "workspace", route.workspace }, { "service", failure.service }, { "route", route.name }, { "status", failure.status },
    }))
  end
end

local TOKENS = { "input", "cached_input", "cache_write", "output" }

--- Counts what a model consumed, when llm-proxy runs on the route. The name of
-- the model comes from the client: it is only kept when the provider knew it.
local function log_model(base)
  local call = soaig.llm.call()
  if not call or not call.usage then
    return
  end
  local model = base .. "," .. metrics.labels({ { "model", call.model } })
  for _, kind in ipairs(TOKENS) do
    metrics.inc("soaig_llm_tokens_total", model .. ',type="' .. kind .. '"', call.usage[kind])
  end
  if call.first_chunk then
    metrics.observe("soaig_llm_first_chunk_seconds", model, call.first_chunk)
  end
end

function _M.log(conf)
  local labels = labels_of(conf)
  local base = metrics.labels(labels)
  metrics.inc("soaig_http_requests_total", base .. ',status="' .. soaig.response.status() .. '"')
  metrics.observe("soaig_http_request_duration_seconds", base, tonumber(ngx.var.request_time) or 0)
  local upstream = total_time(ngx.var.upstream_response_time or ngx.var.soaig_held_duration)
  if upstream then
    metrics.observe("soaig_http_upstream_duration_seconds", base, upstream)
  end
  log_failures()
  log_model(base)
end

return _M
