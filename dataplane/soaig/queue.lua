--- Sends entries in batches, outside of requests.
-- Each worker has its own queue in memory. While the receiver is slow or down, entries
-- wait there. When the queue is full, or after a few minutes, they are dropped:
-- observability never slows traffic down.
local metrics = require "soaig.metrics"

local _M = {}
_M.__index = _M

-- For entries that the receiver refuses, or that cannot be sent.
local ATTEMPTS = 3
local MAX_DELAY_SECONDS = 2
-- Not forever: the queue of a former configuration, with a wrong address, must end.
local OUTAGE_SECONDS = 300
local MAX_ENTRIES = 10000
local MAX_BYTES = 32 * 1024 * 1024
-- All the queues of the worker together have room for this many full ones. Each new
-- configuration makes new queues: during an outage, those of the former ones add up.
local FULL_QUEUES = 2

metrics.define("soaig_queue_dropped_total", "counter", "Log entries and spans lost, by plugin.")

-- What every queue of this worker holds, with the batches on their way.
local held = { entries = 0, bytes = 0 }

local function hold(entries, bytes)
  held.entries, held.bytes = held.entries + entries, held.bytes + bytes
end

--- Options:
--   name         plugin that owns the queue
--   size         entries sent together
--   batch_bytes  largest batch, for entries that are strings of any length. The
--                memory of the queue is then limited too. A longer entry goes alone
--   interval     seconds to wait for more entries, when a batch is not full
--   send         function(entries), returns true, or nil, a message, and whether the
--                receiver refused these entries: it then gets them a few times only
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

--- The next batch, and its bytes.
local function take(self)
  local batch, bytes = {}, 0
  while #batch < self.size and self.first <= self.last do
    local entry = self.entries[self.first]
    local size = weight(self, entry)
    if #batch > 0 and bytes + size > (self.batch_bytes or 0) then
      break
    end
    bytes = bytes + size
    batch[#batch + 1] = entry
    self.entries[self.first] = nil
    self.first = self.first + 1
  end
  self.bytes = self.bytes - bytes
  return batch, bytes
end

--- Whether it is time to lose a batch that did not leave.
local function gives_up(self, attempt, refused)
  if refused then
    self.down_since = nil
    return attempt >= ATTEMPTS
  end
  self.down_since = self.down_since or ngx.now()
  return ngx.now() - self.down_since >= OUTAGE_SECONDS
end

--- Sends a batch, as many times as needed. A worker that stops tries once.
local function deliver(self, batch)
  local attempt = 1
  while true do
    local completed, sent, err, refused = pcall(self.send, batch)
    if completed and sent then
      self.down_since = nil
      return
    end
    if gives_up(self, attempt, refused or not completed) or ngx.worker.exiting() then
      return drop(self, #batch, completed and err or sent)
    end
    ngx.sleep(math.min(attempt, MAX_DELAY_SECONDS))
    attempt = attempt + 1
  end
end

--- Whether a whole batch is ready.
local function is_full(self)
  return self.last - self.first + 1 >= self.size or self.bytes >= (self.batch_bytes or math.huge)
end

local schedule

--- Sends every full batch, after a first one that may be smaller. The entries that came
-- meanwhile wait for more, unless the worker stops: they then leave at once.
local function drain(self)
  while self.first <= self.last do
    local batch, bytes = take(self)
    deliver(self, batch)
    hold(-#batch, -bytes)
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

local function has_room(self, bytes)
  return self.last - self.first + 1 < MAX_ENTRIES and self.bytes + bytes <= MAX_BYTES
    and held.entries < FULL_QUEUES * MAX_ENTRIES and held.bytes + bytes <= FULL_QUEUES * MAX_BYTES
end

--- Adds an entry. Never waits.
function _M:push(entry)
  local bytes = weight(self, entry)
  if not has_room(self, bytes) then
    return drop(self, 1, "the queue is full")
  end
  self.last = self.last + 1
  self.entries[self.last] = entry
  self.bytes = self.bytes + bytes
  hold(1, bytes)
  schedule(self)
end

return _M
