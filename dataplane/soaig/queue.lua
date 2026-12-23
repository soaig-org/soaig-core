--- Sends entries in batches, outside of requests.
-- Each worker has its own queue in memory. When the receiver is slow or down,
-- entries are dropped: observability never slows traffic down.
local metrics = require "soaig.metrics"

local _M = {}
_M.__index = _M

local ATTEMPTS = 3
local MAX_ENTRIES = 10000
local MAX_BYTES = 32 * 1024 * 1024

metrics.define("soaig_queue_dropped_total", "counter", "Log entries and spans lost, by plugin.")

--- Options:
--   name         plugin that owns the queue
--   size         entries sent together
--   batch_bytes  largest batch, for entries that are strings of any length. The
--                memory of the queue is then limited too. A longer entry goes alone
--   interval     seconds to wait for more entries, when a batch is not full
--   send         function(entries), returns true, or nil and a message
function _M.new(options)
  return setmetatable({
    name = options.name,
    size = options.size,
    batch_bytes = options.batch_bytes,
    interval = options.interval,
    send = options.send,
    entries = {},
    first = 1,
    last = 0,
    bytes = 0,
  }, _M)
end

local function drop(self, count, reason)
  metrics.inc("soaig_queue_dropped_total", metrics.labels({ { "plugin", self.name } }), count)
  -- One line per second is enough to know.
  local now = ngx.now()
  if now >= (self.next_message or 0) then
    self.next_message = now + 1
    ngx.log(ngx.ERR, self.name, ": entries lost: ", reason)
  end
end

--- Bytes that count for the limits, 0 when the queue has none.
local function weight(self, entry)
  return self.batch_bytes and #entry or 0
end

local function take(self)
  local batch, bytes = {}, 0
  while #batch < self.size and self.first <= self.last do
    local entry = self.entries[self.first]
    bytes = bytes + weight(self, entry)
    if #batch > 0 and bytes > (self.batch_bytes or 0) then
      break
    end
    batch[#batch + 1] = entry
    self.entries[self.first] = nil
    self.first = self.first + 1
    self.bytes = self.bytes - weight(self, entry)
  end
  return batch
end

local function deliver(self, batch, attempts)
  local reason
  for attempt = 1, attempts do
    if attempt > 1 then
      ngx.sleep(2 ^ (attempt - 2))
    end
    local completed, sent, err = pcall(self.send, batch)
    if completed and sent then
      return
    end
    reason = completed and err or sent
  end
  drop(self, #batch, reason)
end

--- Whether a whole batch is ready.
local function is_full(self)
  return self.last - self.first + 1 >= self.size or self.bytes >= (self.batch_bytes or math.huge)
end

local schedule

--- Sends every full batch, after a first one that may be smaller. The entries that came
-- meanwhile wait for more, unless the worker stops: they then leave at once, and get a
-- single attempt.
local function drain(self)
  while self.first <= self.last do
    deliver(self, take(self), ngx.worker.exiting() and 1 or ATTEMPTS)
    if not is_full(self) and not ngx.worker.exiting() then
      break
    end
  end
  self.sending = false
  if self.first <= self.last then
    schedule(self)
  end
end

local function on_full(_, self)
  drain(self)
end

local function on_interval(_, self)
  self.waiting = false
  if not self.sending then
    self.sending = true
    drain(self)
  end
end

--- Runs a callback later. The flag says that it is on its way.
local function start(self, flag, delay, callback)
  self[flag] = true
  local ok, err = ngx.timer.at(delay, callback, self)
  if not ok then
    self[flag] = false
    ngx.log(ngx.ERR, self.name, ": entries wait for a timer: ", err)
  end
end

--- Sends a full batch now, and a smaller one after the interval.
function schedule(self)
  if self.sending then
    return
  end
  if is_full(self) then
    start(self, "sending", 0, on_full)
  elseif not self.waiting then
    start(self, "waiting", self.interval, on_interval)
  end
end

--- Adds an entry. Never waits.
function _M:push(entry)
  local bytes = self.bytes + weight(self, entry)
  if self.last - self.first + 1 >= MAX_ENTRIES or bytes > MAX_BYTES then
    return drop(self, 1, "the queue is full")
  end
  self.last = self.last + 1
  self.entries[self.last] = entry
  self.bytes = bytes
  schedule(self)
end

return _M
