--- Counters and histograms in Prometheus text format.
-- Each worker accumulates in its own memory and flushes to the shared dictionary
-- every second: the request path takes no lock.
local concat = table.concat
local floor = math.floor
local sort = table.sort

local _M = {}

local FLUSH_SECONDS = 1
local BUCKETS = { 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10 }

local families = {}
local pending = {}

function _M.define(name, kind, help)
  families[name] = { kind = kind, help = help }
end

function _M.escape(value)
  return (tostring(value):gsub('[\\"\n]', { ["\\"] = "\\\\", ['"'] = '\\"', ["\n"] = "\\n" }))
end

--- Formats labels once; the result is meant to be cached by the caller.
function _M.labels(pairs_list)
  local parts = {}
  for i, pair in ipairs(pairs_list) do
    parts[i] = pair[1] .. '="' .. _M.escape(pair[2]) .. '"'
  end
  return concat(parts, ",")
end

local function add(key, amount)
  pending[key] = (pending[key] or 0) + amount
end

function _M.inc(name, labels, amount)
  add(name .. "{" .. labels .. "}", amount or 1)
end

function _M.observe(name, labels, value)
  for i = 1, #BUCKETS do
    if value <= BUCKETS[i] then
      add(name .. "_bucket{" .. labels .. ',le="' .. BUCKETS[i] .. '"}', 1)
      break
    end
  end
  add(name .. "_sum{" .. labels .. "}", value)
  add(name .. "_count{" .. labels .. "}", 1)
end

function _M.flush()
  local dict = ngx.shared.soaig_metrics
  local batch = pending
  pending = {}
  for key, amount in pairs(batch) do
    local _, err = dict:incr(key, amount, 0)
    if err then
      ngx.log(ngx.ERR, "metric dropped: ", err)
    end
  end
end

function _M.init_worker()
  assert(ngx.timer.every(FLUSH_SECONDS, function()
    _M.flush()
  end))
end

local function format_number(value)
  if value == floor(value) then
    return string.format("%d", value)
  end
  return string.format("%.6f", value)
end

--- Turns the sparse buckets of one series into cumulative Prometheus buckets.
local function render_histogram(out, name, labels, series)
  local total = 0
  for _, bound in ipairs(BUCKETS) do
    total = total + (series.buckets[tostring(bound)] or 0)
    out[#out + 1] = name .. "_bucket{" .. labels .. ',le="' .. bound .. '"} ' .. format_number(total)
  end
  local count = series.count or 0
  out[#out + 1] = name .. "_bucket{" .. labels .. ',le="+Inf"} ' .. format_number(count)
  out[#out + 1] = name .. "_sum{" .. labels .. "} " .. format_number(series.sum or 0)
  out[#out + 1] = name .. "_count{" .. labels .. "} " .. format_number(count)
end

--- Splits "name_bucket" into the name of its histogram and "bucket".
local function histogram_part(name)
  local base, part = name:match("^(.*)_(%a+)$")
  if base and families[base] and families[base].kind == "histogram" then
    return base, part
  end
end

--- Adds a value to the series of a histogram: a bucket, the sum or the count.
local function add_part(all_series, labels, part, value)
  local bound
  if part == "bucket" then
    labels, bound = labels:match('^(.*),le="([^"]+)"$')
  end
  local series = all_series[labels] or { buckets = {} }
  all_series[labels] = series
  if bound then
    series.buckets[bound] = value
  else
    series[part] = value
  end
end

--- Values of the dictionary by family, then by labels.
local function group(dict)
  local grouped = {}
  for _, key in ipairs(dict:get_keys(0)) do
    local name, labels = key:match("^([%w_]+){(.*)}$")
    local value = dict:get(key)
    if name and value then
      local histogram, part = histogram_part(name)
      local family = histogram or name
      grouped[family] = grouped[family] or {}
      if histogram then
        add_part(grouped[family], labels, part, value)
      else
        grouped[family][labels] = value
      end
    end
  end
  return grouped
end

local function sorted_keys(map)
  local keys = {}
  for key in pairs(map) do
    keys[#keys + 1] = key
  end
  sort(keys)
  return keys
end

local function render_header(out, name, kind, help)
  out[#out + 1] = "# HELP " .. name .. " " .. help
  out[#out + 1] = "# TYPE " .. name .. " " .. kind
end

local function render_sample(out, name, labels, value)
  out[#out + 1] = name .. (labels == "" and "" or "{" .. labels .. "}") .. " " .. format_number(value)
end

local function render_family(out, name, all_series)
  local family = families[name] or { kind = "untyped", help = name }
  render_header(out, name, family.kind, family.help)
  local render = family.kind == "histogram" and render_histogram or render_sample
  for _, labels in ipairs(sorted_keys(all_series)) do
    render(out, name, labels, all_series[labels])
  end
end

local function render_gauge(out, gauge)
  render_header(out, gauge.name, "gauge", gauge.help)
  for _, sample in ipairs(gauge.samples or { { labels = "", value = gauge.value } }) do
    render_sample(out, gauge.name, sample.labels, sample.value)
  end
end

--- Renders the shared metrics, followed by gauges computed on demand.
function _M.render(gauges)
  local out = {}
  local grouped = group(ngx.shared.soaig_metrics)
  for _, name in ipairs(sorted_keys(grouped)) do
    render_family(out, name, grouped[name])
  end
  for _, gauge in ipairs(gauges or {}) do
    render_gauge(out, gauge)
  end
  return concat(out, "\n") .. "\n"
end

return _M
