--- How full each worker is, over the last minute. A worker of nginx uses one CPU
-- and handles its events in turn: it can be full while the machine looks idle.
-- Each worker wakes up about ten times per second. How late it wakes is how long a
-- request waits before the worker takes care of it.
local cjson = require "cjson.safe"
local ffi = require "ffi"

local max = math.max
local random = math.random

-- Named apart: another module may declare clock_gettime with its own types.
ffi.cdef [[
  int soaig_clock_gettime(int clock, long *time) __asm__("clock_gettime");
]]
local MONOTONIC, PROCESS_CPU = 1, 2

local _M = {}

-- Never regular: Linux gives its CPU time to a limited container every 100 ms, and
-- a worker that always wakes up at that moment would never see itself wait.
local PROBE_MIN_SECONDS, PROBE_SPREAD_SECONDS = 0.05, 0.1
local SLICE_SECONDS = 1
-- The averages cover a minute: a peak that does not last is not a saturation.
local SLICES = 60
local FULL_CPU = 0.9
local LONG_LAG = 0.01
-- A worker that publishes nothing for this long is stuck on one event.
local SILENT_SECONDS = 10

local time = ffi.new("long[2]")

--- Seconds of a clock of the system. The time of nginx stands still while a
-- worker is busy, so it cannot tell how late the worker is.
function _M.clock(id)
  ffi.C.soaig_clock_gettime(id, time)
  return tonumber(time[0]) + tonumber(time[1]) / 1e9
end

local function key(worker)
  return "worker|" .. worker
end

local function start_slice()
  return { started_at = _M.clock(MONOTONIC), cpu_before = _M.clock(PROCESS_CPU), probes = 0, lag = 0, lag_max = 0 }
end

local function probe(slice)
  local pause = PROBE_MIN_SECONDS + random() * PROBE_SPREAD_SECONDS
  -- A timer counts from the time of nginx: bring it up to date first.
  ngx.update_time()
  local due = _M.clock(MONOTONIC) + pause
  ngx.sleep(pause)
  local lag = max(0, _M.clock(MONOTONIC) - due)
  slice.probes, slice.lag, slice.lag_max = slice.probes + 1, slice.lag + lag, max(slice.lag_max, lag)
end

local function finish(slice)
  slice.elapsed = _M.clock(MONOTONIC) - slice.started_at
  slice.cpu = _M.clock(PROCESS_CPU) - slice.cpu_before
end

local function summarize(slices)
  local elapsed, cpu, probes, lag, lag_max = 0, 0, 0, 0, 0
  for _, slice in ipairs(slices) do
    elapsed, cpu = elapsed + slice.elapsed, cpu + slice.cpu
    probes, lag, lag_max = probes + slice.probes, lag + slice.lag, max(lag_max, slice.lag_max)
  end
  local load = { cpu = cpu / elapsed, lag = lag / probes, lag_max = lag_max }
  load.saturated = #slices == SLICES and (load.cpu >= FULL_CPU or load.lag >= LONG_LAG)
  return load
end

local function publish(worker, slices)
  local load = summarize(slices)
  load.seen_at = _M.clock(MONOTONIC)
  ngx.shared.soaig_activity:set(key(worker), cjson.encode(load))
end

local function watch(worker)
  local slices, next_slice = {}, 1
  while not ngx.worker.exiting() do
    local slice = start_slice()
    repeat
      probe(slice)
    until _M.clock(MONOTONIC) - slice.started_at >= SLICE_SECONDS
    finish(slice)
    slices[next_slice] = slice
    next_slice = next_slice % SLICES + 1
    publish(worker, slices)
  end
end

function _M.init_worker()
  assert(ngx.timer.at(0, function(premature)
    if not premature then
      watch(ngx.worker.id())
    end
  end))
end

--- Load of each worker. One that has just started is missing.
function _M.report()
  local dict, now = ngx.shared.soaig_activity, _M.clock(MONOTONIC)
  local report = {}
  for id = 0, ngx.worker.count() - 1 do
    local load = cjson.decode(dict:get(key(id)) or "")
    if load then
      local silence = now - load.seen_at
      local silent = silence >= SILENT_SECONDS
      report[#report + 1] = {
        id = id,
        cpu = load.cpu,
        event_loop_lag = load.lag,
        event_loop_lag_max = silent and max(load.lag_max, silence) or load.lag_max,
        saturated = load.saturated or silent,
      }
    end
  end
  return setmetatable(report, cjson.array_mt)
end

return _M
