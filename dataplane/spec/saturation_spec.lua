describe("saturation", function()
  local MONOTONIC = 1
  local saturation, request, now, cpu

  -- Runs the only worker through periods of { seconds, busy, lag }: each sleep is
  -- late by `lag`, and the worker computes for `busy` of the time.
  local function run(...)
    local periods, current = { ... }, 1
    local ends_at = now + periods[1][1]
    request.sleep = function(duration)
      local _, busy, lag = unpack(periods[current] or periods[#periods])
      now, cpu = now + duration + lag, cpu + (duration + lag) * busy
      if periods[current] and now >= ends_at then
        current = current + 1
        ends_at = periods[current] and now + periods[current][1]
      end
    end
    request.worker.exiting = function() return not periods[current] end
    saturation.init_worker()
    request.timer.callback(false)
  end

  before_each(function()
    helpers.reset()
    now, cpu = 1000, 0
    request = helpers.request()
    request.update_time = function() end
    request.worker = { id = function() return 0 end, count = function() return 1 end }
    saturation = helpers.fresh("soaig.saturation")
    saturation.clock = function(id) return id == MONOTONIC and now or cpu end
  end)
  after_each(helpers.reset)

  it("reads the clocks of the system", function()
    local clock = helpers.fresh("soaig.saturation").clock
    local before = clock(MONOTONIC)
    ngx.sleep(0.01)
    assert.is_true(clock(MONOTONIC) > before)
    assert.is_true(clock(2) > 0)
  end)

  it("measures a worker that has time left", function()
    run({ 70, 0.3, 0.001 })
    local worker = saturation.report()[1]
    assert.equal(0, worker.id)
    assert.near(0.3, worker.cpu, 0.001)
    assert.near(0.001, worker.event_loop_lag, 0.0001)
    assert.near(0.001, worker.event_loop_lag_max, 0.0001)
    assert.is_false(worker.saturated)
  end)

  it("finds a worker that uses its whole CPU", function()
    run({ 70, 0.95, 0.001 })
    assert.is_true(saturation.report()[1].saturated)
  end)

  it("finds a worker that waits for a CPU", function()
    run({ 70, 0.3, 0.012 })
    assert.is_true(saturation.report()[1].saturated)
  end)

  it("waits for a minute before it speaks of saturation", function()
    run({ 30, 1, 0.1 })
    assert.is_false(saturation.report()[1].saturated)
  end)

  it("keeps the longest wait of the last minute, which is not a saturation alone", function()
    run({ 60, 0.1, 0 }, { 0.1, 0.1, 2 }, { 30, 0.1, 0 })
    local worker = saturation.report()[1]
    assert.near(2, worker.event_loop_lag_max, 0.001)
    assert.is_false(worker.saturated)
  end)

  it("forgets what is older than a minute", function()
    run({ 60, 1, 0.1 }, { 70, 0.1, 0 })
    local worker = saturation.report()[1]
    assert.near(0.1, worker.cpu, 0.001)
    assert.near(0, worker.event_loop_lag_max, 0.001)
  end)

  it("finds a worker that is stuck", function()
    run({ 5, 0.1, 0 })
    now = now + 9
    assert.is_false(saturation.report()[1].saturated)
    now = now + 6
    local worker = saturation.report()[1]
    assert.is_true(worker.saturated)
    assert.near(15, worker.event_loop_lag_max, 0.2)
  end)

  it("leaves out a worker that has just started", function()
    run({ 5, 0.1, 0 })
    request.worker.count = function() return 2 end
    assert.equal(1, #saturation.report())
  end)

  it("does nothing in a worker that stops", function()
    saturation.init_worker()
    request.timer.callback(true)
    assert.same({}, saturation.report())
  end)
end)
