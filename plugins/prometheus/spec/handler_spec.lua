local metrics = require "soaig.metrics"
local plugin = require "plugins.prometheus.handler"

describe("prometheus", function()
  after_each(helpers.reset)

  local function call(conf, options)
    local request = helpers.context(options)
    if options.no_route then
      request.ctx.soaig.route = nil
    end
    request.ctx.soaig.llm, request.ctx.soaig.failures = options.llm, options.failures
    plugin.log(conf)
    metrics.flush()
    return metrics.render()
  end

  it("measures requests by route", function()
    local text = call({}, { status = 200, var = { request_time = "0.004", upstream_response_time = "0.001, - : 0.002" } })
    assert.matches('soaig_http_requests_total{workspace="default",service="orders",route="orders",status="200"} 1', text, 1, true)
    assert.matches('soaig_http_request_duration_seconds_sum{workspace="default",service="orders",route="orders"} 0.004000', text, 1, true)
    assert.matches('soaig_http_upstream_duration_seconds_sum{workspace="default",service="orders",route="orders"} 0.003000', text, 1, true)
  end)

  it("can add the consumer", function()
    assert.matches('consumer="app"', call({ per_consumer = true }, { var = {}, consumer = { name = "app" } }))
    assert.matches('consumer=""', call({ per_consumer = true }, { var = {} }))
  end)

  it("counts the services that another one replaced", function()
    local text = call({}, { var = {}, failures = { { service = "first", status = 529 } } })
    assert.matches('soaig_http_fallbacks_total{workspace="default",service="first",route="orders",status="529"} 1', text, 1, true)
  end)

  it("counts requests without route", function()
    local text = call({}, { status = 404, var = {}, no_route = true })
    assert.matches('soaig_http_requests_total{workspace="",service="",route="",status="404"} 1', text, 1, true)
    assert.not_matches("soaig_http_upstream_duration_seconds_count{workspace=\"\"", text, 1, true)
  end)

  it("counts the tokens of a model", function()
    local usage = { input = 10, cached_input = 4, cache_write = 1, output = 3 }
    local text = call({}, { var = {}, llm = { operation = "chat", model = "m", usage = usage, first_chunk = 0.5 } })
    local labels = '{workspace="default",service="orders",route="orders",model="m"'
    assert.matches("soaig_llm_tokens_total" .. labels .. ',type="input"} 10', text, 1, true)
    assert.matches("soaig_llm_tokens_total" .. labels .. ',type="cached_input"} 4', text, 1, true)
    assert.matches("soaig_llm_tokens_total" .. labels .. ',type="output"} 3', text, 1, true)
    assert.matches("soaig_llm_first_chunk_seconds_sum" .. labels .. "} 0.500000", text, 1, true)
    assert.not_matches("made%-up", call({}, { var = {}, llm = { operation = "chat", model = "made-up" } }))
    call({}, { var = {}, llm = { operation = "chat", model = "m", usage = usage } })
  end)
end)
