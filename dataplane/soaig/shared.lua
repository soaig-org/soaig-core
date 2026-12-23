--- Work done once for the requests that need it at the same time.
local semaphore = require "ngx.semaphore"

local _M = {}

-- Longer than the calls to other services, which end by themselves.
local WAIT_SECONDS = 20

-- By owner: { count, semaphore }.
local running = setmetatable({}, { __mode = "k" })

--- Calls work(...), or waits for the call that already runs for this owner, a table.
-- The work leaves its result in the owner. An error reaches the request that ran it.
function _M.run(owner, work, ...)
  local waiting = running[owner]
  if waiting then
    waiting.count = waiting.count + 1
    waiting.semaphore:wait(WAIT_SECONDS)
    return
  end
  waiting = { count = 0, semaphore = semaphore.new() }
  running[owner] = waiting
  local ok, err = pcall(work, ...)
  running[owner] = nil
  if waiting.count > 0 then
    waiting.semaphore:post(waiting.count)
  end
  if not ok then
    error(err, 0)
  end
end

return _M
