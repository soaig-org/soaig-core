local negotiation = require "plugins.compression.negotiation"

describe("negotiation of the compression", function()
  local OFFERED = { { name = "zstd" }, { name = "br" }, { name = "gzip" } }

  for header, expected in pairs({
    ["gzip, deflate, br, zstd"] = "zstd",
    ["gzip, deflate, br"] = "br",
    ["GZIP"] = "gzip",
    ["br;q=0.5, gzip;q=0.8"] = "gzip",
    ["br ; Q=0.5,gzip; q=0.5"] = "br",
    ["*"] = "zstd",
    ["zstd;q=0, *;q=0.1"] = "br",
    ["identity;q=0.5, gzip;q=0.5"] = "gzip",
  }) do
    it("chooses " .. expected .. " for " .. header, function()
      assert.equal(expected, negotiation.choose(header, OFFERED).name)
    end)
  end

  for _, header in ipairs({
    "", ",;, ", "deflate", "gzip;q=0", "*;q=0", "identity", "identity, gzip;q=0.5", "gzip;q=.", "br;q=0.000",
  }) do
    it("leaves the answer as it is for '" .. header .. "'", function()
      assert.is_nil(negotiation.choose(header, OFFERED))
    end)
  end

  it("leaves the answer as it is for a client that says nothing", function()
    assert.is_nil(negotiation.choose(nil, OFFERED))
  end)
end)
