local metrics = require "soaig.metrics"
local queue = require "soaig.queue"

describe("queue", function()
  local request, sent, results, slept, now

  before_each(function()
    sent, results, slept, now = {}, {}, {}, 1000
    request = helpers.request({ sleep = function(seconds) slept[#slept + 1] = seconds end, now = function() return now end })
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
          return nil, result
        end
        return true
      end,
    })
  end

  local function run(premature)
    request.timer.callback(premature or false, unpack(request.timer.arguments))
  end

  it("groups entries", function()
    local q = new()
    for i = 1, 5 do
      q:push(i)
    end
    assert.same({}, sent)
    run()
    assert.same({ "1,2", "3,4", "5" }, sent)
    q:push(6)
    run()
    assert.equal("6", sent[4])
  end)

  it("tries again, then gives up", function()
    local q = new()
    q:push("a")
    results = { "status 500", "crash" }
    run()
    assert.same({ "a", "a", "a" }, sent)
    assert.same({ 1, 2 }, slept)
    assert.same({}, request.logs)

    q:push("b")
    results = { "x", "y", "status 503" }
    run()
    assert.matches("entries lost: status 503", request.logs[1].message)
    metrics.flush()
    assert.equal(1, ngx.shared.soaig_metrics:get('soaig_queue_dropped_total{plugin="test"}'))
  end)

  it("sends what is left when the worker stops", function()
    local q = new()
    q:push("a")
    results = { "refused" }
    run(true)
    assert.same({ "a" }, sent)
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

  it("limits the bytes sent together and kept in memory", function()
    local q = queue.new({
      name = "test", size = 10, batch_bytes = 4, interval = 1,
      send = function(entries) sent[#sent + 1] = table.concat(entries, ",") return true end,
    })
    for _, entry in ipairs({ "aa", "bb", "c", "too long", "d" }) do
      q:push(entry)
    end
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
