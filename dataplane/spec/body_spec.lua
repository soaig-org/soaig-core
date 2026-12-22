local body = require "soaig.body"

describe("body", function()
  after_each(helpers.reset)

  local function accepted(size, service)
    helpers.request({ var = { http_content_length = tostring(size) } })
    return body.accepted(service or {})
  end

  it("applies the default limit", function()
    for value, limit in pairs({ ["1000"] = 1000, ["2k"] = 2048, ["10M"] = 10 * 2 ^ 20, ["1g"] = 2 ^ 30 }) do
      body.init(value, "1g")
      assert.is_true(accepted(limit))
      assert.is_false(accepted(limit + 1))
    end
  end)

  it("prefers the limit of the service, above or below the default", function()
    body.init("1k", "1m")
    assert.is_true(accepted(5000, { max_body_size = 5000 }))
    assert.is_false(accepted(5001, { max_body_size = 5000 }))
    assert.is_false(accepted(11, { max_body_size = 10 }))
  end)

  it("refuses a body that cannot be measured", function()
    helpers.request({ http_version = 2, read_body = function() error("unknown length") end })
    assert.is_false(body.accepted({}))
  end)

  it("refuses settings that make no sense", function()
    for _, value in ipairs({ "", "0", "10mb", "-1", "1.5m" }) do
      assert.error_matches(function() body.init(value, "1g") end, "SOAIG_MAX_BODY_SIZE must be a size")
    end
    assert.error_matches(function() body.init("10m", "x") end, "SOAIG_BODY_SIZE_CEILING must be a size")
    assert.error_matches(function() body.init("2g", "1g") end, "cannot be above")
  end)
end)
