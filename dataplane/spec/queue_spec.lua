local metrics = require "soaig.metrics"

describe("queue", function()
  local queue, request, timers, sent, results, slept, now, exiting

  before_each(function()
    -- The entries that a test leaves behind count for the whole worker.
    queue = helpers.fresh("soaig.queue")
    timers, sent, results, slept, now, exiting = {}, {}, {}, {}, 1000, false
    request = helpers.request({ sleep = function(seconds) slept[#slept + 1], now = seconds, now + seconds end, now = function() return now end })
    request.worker = setmetatable({ exiting = function() return exiting end }, { __index = ngx.worker })
    request.timer.at = function(delay, callback, ...)
      timers[#timers + 1] = { delay = delay, callback = callback, arguments = { ... } }
      return true
    end
  end)
  after_each(function()
    metrics.flush()
    helpers.reset()
  end)

  local function new()
    return queue.new({
      name = "test", size = 2, interval = 1,
      send = function(entries)
        sent[#sent + 1] = table.concat(entries, ",")
        local result = table.remove(results, 1)
        if result == "crash" then
          error("boom")
        elseif result then
          return nil, result, result == "refused"
        end
        return true
      end,
    })
  end

  --- Runs the oldest timer, and returns its delay.
  local function run()
    local timer = table.remove(timers, 1)
    timer.callback(exiting, unpack(timer.arguments))
    return timer.delay
  end

  it("waits for more entries before it sends a small batch", function()
    local q = new()
    q:push(1)
    assert.same({}, sent)
    assert.equal(1, run())
    assert.same({ "1" }, sent)
    assert.same({}, timers)
    q:push(2)
    assert.equal(1, run())
    assert.same({ "1", "2" }, sent)
  end)

  it("sends full batches without waiting", function()
    local q = new()
    for i = 1, 5 do
      q:push(i)
    end
    assert.equal(2, #timers)
    local interval = table.remove(timers, 1)
    assert.equal(0, run())
    assert.same({ "1,2", "3,4" }, sent)
    timers[1] = interval
    assert.equal(1, run())
    assert.same({ "1,2", "3,4", "5" }, sent)
    assert.same({}, timers)
  end)

  it("sends one batch at a time", function()
    local q
    q = queue.new({
      name = "test", size = 2, interval = 1,
      send = function(entries)
        sent[#sent + 1] = table.concat(entries, ",")
        if #sent == 1 then
          -- Entries come, and the interval ends, during the first call.
          for _, entry in ipairs({ "c", "d", "e" }) do
            q:push(entry)
          end
          run()
        end
        return true
      end,
    })
    q:push("a")
    q:push("b")
    table.insert(timers, 1, table.remove(timers))
    run()
    assert.same({ "a,b", "c,d" }, sent)
    assert.equal(1, run())
    assert.same({ "a,b", "c,d", "e" }, sent)
  end)

  it("tries again, then gives up on what the receiver refuses", function()
    local q = new()
    q:push("a")
    results = { "status 500", "crash" }
    run()
    assert.same({ "a", "a", "a" }, sent)
    assert.same({ 1, 2 }, slept)
    assert.same({}, request.logs)

    q:push("b")
    results = { "refused", "refused", "refused" }
    run()
    assert.matches("entries lost: refused", request.logs[1].message)
    metrics.flush()
    assert.equal(1, ngx.shared.soaig_metrics:get('soaig_queue_dropped_total{plugin="test"}'))
  end)

  it("keeps the entries while the receiver is down, for a few minutes", function()
    local q = new()
    q:push("a")
    for i = 1, 100 do
      results[i] = "connection refused"
    end
    run()
    assert.equal(101, #sent)
    assert.same({}, request.logs)

    for i = 1, 1000 do
      results[i] = "connection refused"
    end
    q:push("b")
    run()
    assert.matches("entries lost: connection refused", request.logs[1].message)
    -- What comes later is tried once, until the receiver is back.
    local before = #sent
    q:push("c")
    run()
    assert.equal(before + 1, #sent)
    results = {}
    q:push("d")
    run()
    results = { "connection refused" }
    q:push("e")
    run()
    assert.equal("e", sent[#sent])
    assert.equal(before + 4, #sent)
  end)

  it("does not hold a worker that stops while the receiver is down", function()
    local q = new()
    q:push("a")
    results = { "connection refused", "connection refused" }
    request.sleep = function() exiting = true end
    run()
    assert.same({ "a", "a" }, sent)
    assert.matches("entries lost", request.logs[1].message)
  end)

  it("sends what is left when the worker stops", function()
    local q = new()
    for _, entry in ipairs({ "a", "b", "c" }) do
      q:push(entry)
    end
    results = { "refused" }
    exiting = true
    run()
    run()
    assert.same({ "a,b", "c" }, sent)
    assert.same({}, slept)
  end)

  it("drops entries rather than filling the memory", function()
    local q = new()
    for i = 1, 10003 do
      q:push(i)
    end
    assert.equal(1, #request.logs)
    assert.matches("the queue is full", request.logs[1].message)
    now = now + 1
    q:push(0)
    assert.equal(2, #request.logs)
  end)

  it("keeps one limit for the queues of all the configurations", function()
    for _ = 1, 3 do
      local q = new()
      for i = 1, 8000 do
        q:push(i)
      end
    end
    assert.equal(1, #request.logs)
    metrics.flush()
    assert.equal(4000, ngx.shared.soaig_metrics:get('soaig_queue_dropped_total{plugin="test"}'))

    -- A queue that empties makes room for the others. The second timer has a full batch.
    table.remove(timers, 1)
    run()
    new():push("a")
    assert.equal(1, #request.logs)
  end)

  it("keeps one limit for the bytes of all the configurations", function()
    local megabyte, last = ("x"):rep(1024 * 1024)
    for _ = 1, 3 do
      last = queue.new({ name = "test", size = 10, batch_bytes = 1, interval = 1, send = function() return true end })
      for _ = 1, 32 do
        last:push(megabyte)
      end
    end
    assert.equal(1, #request.logs)
    metrics.flush()
    assert.equal(32, ngx.shared.soaig_metrics:get('soaig_queue_dropped_total{plugin="test"}'))
    table.remove(timers, 1)
    run()
    last:push(megabyte)
    assert.equal(1, #request.logs)
  end)

  it("limits the bytes sent together and kept in memory", function()
    local q = queue.new({
      name = "test", size = 10, batch_bytes = 4, interval = 1,
      send = function(entries) sent[#sent + 1] = table.concat(entries, ",") return true end,
    })
    for _, entry in ipairs({ "aa", "bb", "c", "too long", "d" }) do
      q:push(entry)
    end
    local interval = table.remove(timers, 1)
    assert.equal(0, run())
    assert.same({ "aa,bb", "c", "too long" }, sent)
    timers[1] = interval
    run()
    assert.same({ "aa,bb", "c", "too long", "d" }, sent)

    local megabyte = ("x"):rep(1024 * 1024)
    for _ = 1, 32 do
      q:push(megabyte)
    end
    assert.same({}, request.logs)
    q:push("y")
    assert.matches("the queue is full", request.logs[1].message)
    run()
    q:push("z")
    assert.equal(1, #request.logs)
  end)

  it("waits for the next entry when no timer is available", function()
    request.timer.at = function() return nil, "too many timers" end
    local q = new()
    q:push("a")
    assert.matches("too many timers", request.logs[1].message)
    request.timer.at = function(_, callback, ...) callback(false, ...) return true end
    q:push("b")
    assert.same({ "a,b" }, sent)
  end)
end)
