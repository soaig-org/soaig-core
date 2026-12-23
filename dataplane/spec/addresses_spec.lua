local addresses = require "soaig.addresses"

describe("addresses", function()
  it("tells the ones of the internet", function()
    for text, public in pairs({
      ["198.51.100.7"] = true, ["9.255.255.255"] = true, ["172.32.0.1"] = true, ["2001:db8::1"] = true,
      ["::ffff:198.51.100.7"] = true, ["10.1.2.3"] = false, ["172.31.255.255"] = false, ["192.168.0.1"] = false,
      ["100.64.0.1"] = false, ["127.0.0.1"] = false, ["169.254.1.1"] = false, ["255.255.255.255"] = false,
      ["::1"] = false, ["fd00::1"] = false, ["fe80::1"] = false, ["::ffff:10.0.0.1"] = false,
    }) do
      assert.equal(public, addresses.is_public(addresses.parse(text)), text)
    end
    assert.is_nil(addresses.parse("unix:"))
  end)

  it("names what one client holds", function()
    for text, holder in pairs({
      ["198.51.100.7"] = "198.51.100.7", ["::ffff:198.51.100.7"] = "198.51.100.7",
      ["2001:db8:1:2:3:4:5:6"] = "2001:db8:1:2::/64", ["2001:db8::1"] = "2001:db8::/64", ["::1"] = "::/64",
    }) do
      assert.equal(holder, addresses.holder(addresses.parse(text)))
    end
  end)

  it("finds an address in ranges", function()
    local ranges = addresses.ranges({ "192.0.2.7", "10.0.0.0/9", "2001:db8::/33" })
    for text, found in pairs({
      ["192.0.2.7"] = true, ["192.0.2.8"] = false, ["10.127.0.1"] = true, ["10.128.0.1"] = false,
      ["2001:db8:7fff::1"] = true, ["2001:db8:8000::1"] = false,
    }) do
      assert.equal(found, addresses.within(ranges, addresses.parse(text)), text)
    end
    assert.same({ nil, "invalid address nowhere" }, { addresses.ranges({ "192.0.2.7", "nowhere" }) })
  end)
end)
