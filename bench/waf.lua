-- The same request again and again: a GET, or a POST with that many JSON objects.
local objects = tonumber(os.getenv("OBJECTS"))
local path = "/" .. os.getenv("ROUTE") .. "/orders/42?page=2&sort=name"

wrk.headers["User-Agent"] = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36"
wrk.headers["Accept"] = "application/json"
if objects > 0 then
  local list = {}
  for i = 1, objects do
    list[i] = '{"id":' .. i .. ',"name":"Marie Dupont","address":"12 rue de la Paix","note":"Please call before noon"}'
  end
  wrk.method = "POST"
  wrk.headers["Content-Type"] = "application/json"
  wrk.body = "[" .. table.concat(list, ",") .. "]"
end
wrk.path = path

function done(summary, latency)
  local errors = summary.errors
  print(string.format("RESULT %.0f %.3f %.3f %d", summary.requests / summary.duration * 1e6,
    latency:percentile(50) / 1000, latency:percentile(99) / 1000,
    errors.status + errors.connect + errors.read + errors.write + errors.timeout))
end
