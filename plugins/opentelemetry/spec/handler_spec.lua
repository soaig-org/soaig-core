local cjson = require "cjson.safe"
local plugin = require "plugins.opentelemetry.handler"
local soaig = require "soaig"

local TRACE, PARENT = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"

describe("opentelemetry", function()
  local posted

  before_each(function()
    posted = nil
    stub(soaig.http, "post", function(_, _, body)
      posted = cjson.decode(body)
      return true
    end)
  end)
  after_each(function()
    soaig.http.post:revert()
    helpers.reset()
  end)

  local function call(traceparent, options)
    options = options or {}
    local conf = plugin.prepare({
      endpoint = "http://collector/v1/traces", headers = { A = "1" }, service_name = "gw",
      sampling_ratio = options.ratio or 1, batch_size = 10, flush_interval = 1,
    })
    local request = helpers.context({
      headers = { traceparent = traceparent }, status = options.status, path = "/a",
      var = { request_time = "0.25", upstream_response_time = options.upstream_time or "0.125" }, start_time = 1700000000.5,
    })
    request.ctx.soaig.llm = options.llm
    if options.unrouted then
      request.ctx.soaig.route = nil
    else
      plugin.access(conf)
    end
    plugin.log(conf)
    if request.timer.callback then
      request.timer.callback(false, unpack(request.timer.arguments))
    end
    local span = posted and posted.resourceSpans[1].scopeSpans[1].spans[1]
    return span, request.request_headers.traceparent
  end

  it("continues the trace of the client", function()
    local span, sent = call("00-" .. TRACE .. "-" .. PARENT .. "-01")
    assert.equal(TRACE, span.traceId)
    assert.equal(PARENT, span.parentSpanId)
    assert.equal("00-" .. TRACE .. "-" .. span.spanId .. "-01", sent)
    assert.equal("GET orders", span.name)
    assert.equal("1700000000500000000", span.startTimeUnixNano)
    assert.equal("1700000000750000000", span.endTimeUnixNano)
    assert.is_nil(span.status)
    assert.same({ key = "http.response.status_code", value = { intValue = "200" } }, span.attributes[2])
    assert.same({ key = "soaig.upstream.duration", value = { doubleValue = 0.125 } }, span.attributes[#span.attributes])
    assert.same({ key = "service.name", value = { stringValue = "gw" } }, posted.resourceSpans[1].resource.attributes[1])
  end)

  it("gives a duration the same type when it is zero", function()
    local span = call(nil, { upstream_time = "0.000" })
    assert.same({ key = "soaig.upstream.duration", value = { doubleValue = 0 } }, span.attributes[#span.attributes])
  end)

  it("respects the decision of the client", function()
    local span, sent = call("00-" .. TRACE .. "-" .. PARENT .. "-00")
    assert.is_nil(span)
    assert.matches("^00%-" .. TRACE .. "%-%x+%-00$", sent)
  end)

  it("starts a trace", function()
    for _, header in ipairs({
      "", "nonsense", "ff-" .. TRACE .. "-" .. PARENT .. "-01", "00-" .. ("0"):rep(32) .. "-" .. PARENT .. "-01",
      "00-" .. TRACE:upper() .. "-" .. PARENT .. "-01", "00-" .. TRACE .. "-" .. ("0"):rep(16) .. "-01",
    }) do
      local span = call(header, { status = 502 })
      assert.equal(32, #span.traceId)
      assert.not_equal(TRACE, span.traceId)
      assert.is_nil(span.parentSpanId)
      assert.same({ code = 2 }, span.status)
    end
    posted = nil
    local span, sent = call(nil, { ratio = 0 })
    assert.matches("%-00$", sent)
    assert.is_nil(span)
  end)

  it("records requests that match no route", function()
    local span = call(nil, { unrouted = true, status = 404 })
    assert.equal("GET", span.name)
  end)

  it("describes a call to a model", function()
    local function names(llm)
      local found = {}
      for _, item in ipairs(call(nil, { llm = llm }).attributes) do
        found[item.key] = item.value.stringValue or item.value.intValue
      end
      return found
    end
    local found = names({
      operation = "messages", format = "anthropic", model = "m",
      usage = { input = 10, cached_input = 4, cache_write = 1, output = 3 },
    })
    assert.equal("chat", found["gen_ai.operation.name"])
    assert.equal("anthropic", found["gen_ai.provider.name"])
    assert.equal("m", found["gen_ai.request.model"])
    assert.equal("10", found["gen_ai.usage.input_tokens"])
    assert.equal("4", found["gen_ai.usage.cache_read.input_tokens"])
    assert.equal("3", found["gen_ai.usage.output_tokens"])
    assert.equal("embeddings", names({ operation = "embeddings" })["gen_ai.operation.name"])
  end)
end)
