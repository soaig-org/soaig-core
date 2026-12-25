local writer = dofile("plugins/geoip/spec/mmdb_file.lua")

describe("geoip countries", function()
  local countries, path, folder, request

  local function write(content)
    local file = assert(io.open(path, "w"))
    file:write(content)
    file:close()
  end

  local function put(networks, records, options)
    write(writer.build(networks, records, options))
  end

  --- A database where 0.0.0.0/1 is in this country.
  local function put_country(code, options)
    put({ { writer.ipv4("0"), 0 } }, writer.encode({ country = { iso_code = code } }), options)
  end

  before_each(function()
    countries = helpers.fresh("plugins.geoip.countries")
    path = os.tmpname()
    folder = path .. ".d"
    os.execute("mkdir -p " .. folder)
    request = helpers.request()
  end)
  after_each(function()
    os.remove(path)
    os.execute("rm -rf " .. folder)
    package.loaded["plugins.geoip.countries"] = nil
    helpers.reset()
  end)

  it("finds the country of an address", function()
    put_country("FR")
    countries.open(path, folder)
    for _ = 1, 2 do
      assert.equal("FR", countries.of("\10\0\0\1"))
      assert.equal("FR", countries.of(("\0"):rep(10) .. "\255\255\10\0\0\1"))
      assert.is_nil(countries.of("\200\0\0\1"))
    end
    assert.is_nil(countries.of(""))
    assert.matches("built on 2025%-12%-22", request.logs[1].message)
  end)

  it("reads the databases that name the country in another way", function()
    local first = writer.encode({ country = "France", country_code = "FR" })
    local networks = { { writer.ipv4("0"), 0 }, { writer.ipv4("1"), #first } }
    put(networks, first .. writer.encode({ continent = "EU" }))
    countries.open(path, folder)
    assert.equal("FR", countries.of("\10\0\0\1"))
    for _ = 1, 2 do
      assert.is_nil(countries.of("\200\0\0\1"))
    end
  end)

  it("follows changes, and keeps the last database that can be read", function()
    put_country("FR")
    countries.open(path, folder)
    countries.refresh(path, folder)
    assert.equal(1, #request.logs)

    put_country("BE", { build_epoch = 1766448000 })
    countries.refresh(path, folder)
    assert.equal("BE", countries.of("\10\0\0\1"))

    os.remove(path)
    countries.refresh(path, folder)
    assert.matches("countries not loaded: .*No such file", request.logs[3].message)
    write("half a file")
    countries.refresh(path, folder)
    assert.equal("countries not loaded: " .. path .. ": not a MaxMind DB file", request.logs[4].message)
    assert.equal("BE", countries.of("\10\0\0\1"))
  end)

  it("frees at once a database that it does not use any more", function()
    local file = require "plugins.geoip.file"
    local free, freed = file.free, 0
    file.free = function(bytes)
      freed = freed + 1
      free(bytes)
    end
    finally(function() file.free = free end)

    put_country("FR")
    countries.open(path, folder)
    assert.equal(0, freed)
    put_country("BE", { build_epoch = 1766448000 })
    countries.refresh(path, folder)
    assert.equal(1, freed)
    write("half a file")
    countries.refresh(path, folder)
    assert.equal(2, freed)
    collectgarbage()
    assert.equal("BE", countries.of("\10\0\0\1"))
  end)

  it("does not start without its database", function()
    os.remove(path)
    assert.has_error(function() countries.open(path, folder) end)
  end)

  it("knows no country before its database is loaded", function()
    assert.is_nil(countries.of("\10\0\0\1"))
  end)

  it("prefers the database of the operator, then the one of the package", function()
    local image = "/opt/soaig/geoip/country.mmdb"
    assert.equal(image, countries.path(nil, folder))
    put_country("FR")
    assert(os.rename(path, folder .. "/country.mmdb"))
    assert.equal(folder .. "/country.mmdb", countries.path(nil, folder))
    assert.equal(folder .. "/country.mmdb", countries.path("", folder))
    assert.equal("/mine.mmdb", countries.path("/mine.mmdb", folder))
  end)

  it("reads the database of its package", function()
    put_country("FR")
    assert(os.rename(path, folder .. "/country.mmdb"))
    countries.open(nil, folder)
    assert.equal("FR", countries.of("\10\0\0\1"))
  end)
end)
