local mmdb = require "plugins.geoip.mmdb"
local writer = dofile("plugins/geoip/spec/mmdb_file.lua")

describe("mmdb", function()
  local function read(content, address)
    local database = assert(mmdb.open(content, #content))
    local record = database:find(address)
    return record and database:read(record)
  end

  --- What a database of one network gives for a value.
  local function decoded(records, position)
    return read(writer.build({ { writer.ipv4("0"), position or 0 } }, records), "\1\2\3\4")
  end

  it("finds an address, whatever the size of the records", function()
    local records = writer.encode("ten") .. writer.encode("six")
    local networks = { { writer.ipv4("00001010"), 0 }, { "0010000000000001", 4 } }
    for _, size in ipairs({ 24, 28, 32 }) do
      local content = writer.build(networks, records, { record_size = size })
      assert.equal("ten", read(content, "\10\1\2\3"))
      assert.equal("six", read(content, "\32\1" .. ("\7"):rep(14)))
      assert.is_nil(read(content, "\11\0\0\0"))
      assert.is_nil(read(content, "\255" .. ("\0"):rep(15)))
      assert.is_nil(read(content, ""))
    end
  end)

  it("reads a database of IPv4 only", function()
    local content = writer.build({ { "00001010", 0 }, { ("1"):rep(32), 0 } }, writer.encode("ten"), { ip_version = 4 })
    assert.equal("ten", read(content, "\10\1\2\3"))
    assert.equal("ten", read(content, "\255\255\255\255"))
    assert.is_nil(read(content, "\255\255\255\254"))
    assert.is_nil(read(content, ("\0"):rep(16)))
  end)

  it("reads every type of value", function()
    local record = {
      text = "a", number = 70000, yes = true, no = false, list = { "a", { b = 1 } },
      double = writer.raw("\104" .. ("\0"):rep(8)), after = "z",
    }
    local value = decoded(writer.encode(record))
    assert.equal(8, #value.double)
    value.double, record.double = nil, nil
    assert.same(record, value)
  end)

  it("reads texts of every length", function()
    for _, length in ipairs({ 0, 28, 29, 284, 285, 65820, 65821, 70000 }) do
      assert.equal(("a"):rep(length), decoded(writer.encode(("a"):rep(length))))
    end
  end)

  it("follows pointers of every size", function()
    for size, target in ipairs({ 1500, 300000, 600000, 700000 }) do
      local before = writer.encode({ first = writer.pointer(target, size), second = "b" })
      local records = before .. ("\0"):rep(target - #before) .. writer.encode("a")
      assert.same({ first = "a", second = "b" }, decoded(records))
    end
  end)

  it("fails on a record that is broken", function()
    local function failure(records)
      return select(2, pcall(decoded, records))
    end
    assert.matches("too deep", failure(writer.encode(writer.pointer(0, 1))))
    assert.matches("unknown type 12", failure("\0\5"))
    assert.matches("after the end", failure(writer.raw("\95\255\255\255").raw))
    assert.matches("after the end", failure(writer.encode(writer.pointer(2 ^ 32 - 1, 4))))
  end)

  it("refuses what is not a database", function()
    local function refusal(content)
      local database, err = mmdb.open(content, #content)
      assert.is_nil(database)
      return err
    end
    local content = writer.build({ { "0", 0 } }, writer.encode("a"))
    assert.equal("not a MaxMind DB file", refusal(""))
    assert.equal("not a MaxMind DB file", refusal(content:sub(1, 20)))
    assert.equal("the file is not complete", refusal(content:sub(20)))
    assert.equal("unknown size of records", refusal(writer.build({ { "0", 0 } }, "", { announced_size = 20 })))
    assert.matches("after the end of the file", refusal(content:sub(1, -3)))
  end)
end)
