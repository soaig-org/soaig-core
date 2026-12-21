--- Sends entries in batches, outside of requests.
-- Each worker has its own queue in memory. When the receiver is slow or down,
-- entries are dropped: observability never slows traffic down.
local metrics = require "soaig.metrics"

local _M = {}
_M.__index = _M

local ATTEMPTS = 3
local MAX_ENTRIES = 10000

metrics.define("soaig_queue_dropped_total", "counter", "Log entries and spans lost, by plugin.")

--- Options:
--   name      plugin that owns the queue
--   size      entries sent together
--   interval  seconds to wait for more entries
--   send      function(entries), returns true, or nil and a message
function _M.new(options)
  return setmetatable({
    name = options.name,
    size = options.size,
    interval = options.interval,
    send = options.send,
    entries = {},
    first = 1,
    last = 0,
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

local function take(self)
  local batch = {}
  while #batch < self.size and self.first <= self.last do
    batch[#batch + 1] = self.entries[self.first]
    self.entries[self.first] = nil
    self.first = self.first + 1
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

local function drain(premature, self)
  -- When the worker stops, what is left gets a single attempt.
  while self.first <= self.last do
    deliver(self, take(self), premature and 1 or ATTEMPTS)
  end
  self.scheduled = false
end

--- Adds an entry. Never waits.
function _M:push(entry)
  if self.last - self.first + 1 >= MAX_ENTRIES then
    return drop(self, 1, "the queue is full")
  end
  self.last = self.last + 1
  self.entries[self.last] = entry
  if not self.scheduled then
    self.scheduled = true
    local ok, err = ngx.timer.at(self.interval, drain, self)
    if not ok then
      self.scheduled = false
      ngx.log(ngx.ERR, self.name, ": entries wait for a timer: ", err)
    end
  end
end

return _M
