local soaig = require "soaig"
local plugin = require "plugins.geoip.handler"
local countries = require "plugins.geoip.countries"
local traffic = require "plugins.geoip.traffic"

describe("geoip", function()
  local country
  local real = { of = countries.of, open = countries.open, refresh = countries.refresh }

  before_each(function()
    traffic.flush()
    helpers.reset()
    countries.of = function(address) return address == "bytes" and country or nil end
  end)
  after_each(function()
    countries.of, countries.open, countries.refresh = real.of, real.open, real.refresh
    helpers.reset()
  end)

  local function call(config, from, headers, address)
    country = from
    local request = helpers.context({ headers = headers, var = { remote_addr = address, binary_remote_addr = "bytes" } })
    plugin.access(plugin.prepare(config))
    return request
  end

  it("allows listed countries only", function()
    local config = { allow = { "FR", "BE" } }
    assert.is_nil(call(config, "FR").exited)
    assert.is_nil(call(config, "BE").exited)
    assert.equal(403, call(config, "US").exited)
    assert.equal(403, call(config, nil).exited)
  end)

  it("refuses denied countries first", function()
    local config = { allow = { "FR", "BE" }, deny = { "BE" } }
    assert.is_nil(call(config, "FR").exited)
    assert.equal(403, call(config, "BE").exited)
    assert.is_nil(call({ deny = { "BE" } }, "US").exited)
    assert.is_nil(call({ deny = { "BE" } }, nil).exited)
  end)

  it("names XX the addresses without a known country", function()
    assert.is_nil(call({ allow = { "FR", "XX" } }, nil).exited)
    assert.equal(403, call({ deny = { "XX" } }, nil).exited)
  end)

  it("never refuses the listed addresses, whatever their country", function()
    local config = { allow = { "FR" }, deny = { "US" }, never = { "192.0.2.0/24", "2001:db8::/32" } }
    for _, address in ipairs({ "192.0.2.7", "2001:db8::1" }) do
      local request = call(config, "US", nil, address)
      assert.is_nil(request.exited)
      assert.equal("US", request.ctx.soaig.annotations.country)
      assert.is_nil(call(config, nil, nil, address).exited)
    end
    assert.equal(403, call(config, "US", nil, "198.51.100.1").exited)
    assert.equal(403, call(config, "US", nil, "unix:").exited)
  end)

  it("refuses a configuration with a broken address", function()
    local conf, err = plugin.prepare({ never = { "300.0.0.1" } })
    assert.is_nil(conf)
    assert.is_string(err)
  end)

  it("tells the country to the service, whatever the client says", function()
    local config = { header_name = "X-Country-Code" }
    assert.equal("FR", call(config, "FR", { ["x-country-code"] = "US" }).request_headers["x-country-code"])
    assert.equal("XX", call(config, nil).request_headers["X-Country-Code"])
    assert.same({}, call({}, "FR").request_headers)
  end)

  it("tells the country to the plugins that write logs, refused or not", function()
    assert.equal("FR", call({}, "FR").ctx.soaig.annotations.country)
    assert.equal("US", call({ deny = { "US" } }, "US").ctx.soaig.annotations.country)
    assert.equal("US", soaig.request.country())
  end)

  it("shows the requests to the portal by country, refused or not", function()
    call({}, "FR")
    call({ deny = { "FR" } }, "FR")
    call({}, nil)
    traffic.flush()
    assert.same({
      { workspace = "default", country = "FR", requests = 2 },
      { workspace = "default", country = "XX", requests = 1 },
    }, traffic.report())
  end)

  describe("beside the requests", function()
    local now, opened, refreshed

    before_each(function()
      now, refreshed = 1000, {}
      helpers.request().time = function() return now end
      countries.open = function(given, folder) opened = { given, folder } end
      countries.refresh = function(given, folder) refreshed[#refreshed + 1] = { given, folder } end
      plugin.init("/plugins/geoip")
    end)

    it("reads the database of its folder when it starts", function()
      assert.same({ nil, "/plugins/geoip" }, opened)
    end)

    it("shares its counts every second, for the control plane", function()
      traffic.count("shop", "FR")
      assert.same({}, plugin.report().countries)
      plugin.every_second()
      assert.same({ { workspace = "shop", country = "FR", requests = 1 } }, plugin.report().countries)
    end)

    it("looks at its database every minute", function()
      now = now + 59
      plugin.every_second()
      assert.same({}, refreshed)
      now = now + 1
      plugin.every_second()
      plugin.every_second()
      assert.same({ { nil, "/plugins/geoip" } }, refreshed)
    end)
  end)
end)
