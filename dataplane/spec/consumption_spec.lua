local consumption = require "soaig.consumption"

describe("consumption", function()
  local function output(request, operation)
    return consumption.estimate({ request = request, operation = operation }, 1000).output
  end

  it("estimates the input from the length of the texts of the request", function()
    local call = { request = { model = "gpt4", messages = { { content = string.rep("word ", 8) } }, stream = true } }
    assert.same({ input = 11, cached_input = 0, cache_write = 0, output = 1000 }, consumption.estimate(call, 1000))
  end)

  it("counts an image by its size for the model, not by its bytes", function()
    assert.equal(1500, consumption.estimate({ request = { string.rep("A", 100000) } }, 0).input)
    assert.equal(1000, consumption.estimate({ request = { string.rep("two words\n", 400) } }, 0).input)
  end)

  it("expects the largest output that the request allows", function()
    assert.equal(200, output({ max_tokens = 50, max_output_tokens = 200 }))
    assert.equal(1000, output({ max_tokens = 5000 }))
    assert.equal(0, output({ max_tokens = 50 }, "embeddings"))
  end)

  it("ignores a limit that would give tokens back", function()
    assert.equal(1000, output({ max_tokens = -5, max_output_tokens = 0 / 0, max_completion_tokens = "10" }))
  end)

  describe("once the call is over", function()
    local estimate = { input = 100, cached_input = 0, cache_write = 0, output = 300 }
    local usage = { input = 90, cached_input = 20, cache_write = 10, output = 40 }

    it("takes what the provider reported", function()
      assert.same({ input = 60, cached_input = 20, cache_write = 10, output = 40 },
        consumption.final({ usage = usage, complete = true }, 200, estimate))
    end)

    it("counts nothing for an error or an answer of the cache", function()
      assert.is_nil(consumption.final({ usage = usage, complete = true, cached = true }, 200, estimate))
      assert.is_nil(consumption.final({}, 500, estimate))
    end)

    it("keeps the estimate when the client left or the gateway stopped waiting", function()
      assert.same(estimate, consumption.final({}, 499, estimate))
      assert.same(estimate, consumption.final({}, 504, estimate))
    end)

    it("counts one token for each event of a stream that was cut", function()
      assert.equal(500, consumption.final({ usage = usage, events = 500 }, 200, estimate).output)
      assert.equal(300, consumption.final({ usage = usage, events = 3 }, 200, estimate).output)
    end)
  end)
end)
