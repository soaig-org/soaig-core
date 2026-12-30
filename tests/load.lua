-- Spreads the requests over every route.
local routes = tonumber(os.getenv("ROUTES"))
local current = 0

function request()
  current = current % routes + 1
  return wrk.format("GET", "/service-" .. current .. "/items/42")
end

function done(summary, latency)
  local errors = summary.errors
  print(string.format("RESULT %.0f %.3f %.3f %d", summary.requests / summary.duration * 1e6,
    latency:percentile(50) / 1000, latency:percentile(99) / 1000,
    errors.status + errors.connect + errors.read + errors.write + errors.timeout))
end
