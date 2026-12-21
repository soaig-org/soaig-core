describe("metrics", function()
  local metrics

  before_each(function()
    helpers.reset()
    metrics = helpers.fresh("soaig.metrics")
  end)
  after_each(helpers.reset)

  it("escapes labels", function()
    assert.equal([[a="x\"y\\z\nw",b="1"]], metrics.labels({ { "a", 'x"y\\z\nw' }, { "b", 1 } }))
  end)

  it("renders counters", function()
    metrics.define("hits_total", "counter", "Hits.")
    metrics.inc("hits_total", 'a="1"')
    metrics.inc("hits_total", 'a="1"', 4)
    metrics.inc("unknown_total", "")
    assert.equal("\n", metrics.render())
    metrics.flush()
    assert.equal(table.concat({
      "# HELP hits_total Hits.", "# TYPE hits_total counter", 'hits_total{a="1"} 5',
      "# HELP unknown_total unknown_total", "# TYPE unknown_total untyped", "unknown_total 1", "",
    }, "\n"), metrics.render())
  end)

  it("renders cumulative histograms", function()
    metrics.define("duration_seconds", "histogram", "Duration.")
    for _, value in ipairs({ 0.0005, 0.02, 0.02, 60 }) do
      metrics.observe("duration_seconds", 'a="1"', value)
    end
    metrics.flush()
    local text = metrics.render()
    assert.matches('duration_seconds_bucket{a="1",le="0.001"} 1\n', text, 1, true)
    assert.matches('duration_seconds_bucket{a="1",le="0.025"} 3\n', text, 1, true)
    assert.matches('duration_seconds_bucket{a="1",le="10"} 3\n', text, 1, true)
    assert.matches('duration_seconds_bucket{a="1",le="+Inf"} 4\n', text, 1, true)
    assert.matches('duration_seconds_sum{a="1"} 60.040500\n', text, 1, true)
    assert.matches('duration_seconds_count{a="1"} 4\n', text, 1, true)
  end)

  it("renders gauges", function()
    assert.matches("# TYPE up gauge\nup 0.500000\n", metrics.render({ { name = "up", help = "Up.", value = 0.5 } }))
  end)

  it("flushes on a timer", function()
    local request = helpers.request()
    metrics.init_worker()
    metrics.inc("hits_total", "")
    request.timer.callback()
    assert.matches("hits_total 1", metrics.render())
  end)

  it("reports a metric that does not fit", function()
    local request = helpers.request()
    request.shared = { soaig_metrics = { incr = function() return nil, "no memory" end } }
    metrics.inc("hits_total", "")
    metrics.flush()
    assert.matches("no memory", request.logs[1].message)
  end)
end)
