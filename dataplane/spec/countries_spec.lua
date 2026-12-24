local writer = dofile("dataplane/spec/mmdb_file.lua")

describe("countries", function()
  local countries, path, request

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
    countries = helpers.fresh("soaig.countries")
    path = os.tmpname()
    request = helpers.request()
  end)
  after_each(function()
    os.remove(path)
    package.loaded["soaig.countries"] = nil
    helpers.reset()
  end)

  it("finds the country of an address", function()
    put_country("FR")
    countries.init(path)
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
    countries.init(path)
    assert.equal("FR", countries.of("\10\0\0\1"))
    for _ = 1, 2 do
      assert.is_nil(countries.of("\200\0\0\1"))
    end
  end)

  it("follows changes, and keeps the last database that can be read", function()
    put_country("FR")
    countries.init(path)
    countries.init_worker(path)
    request.timer.callback(false)
    assert.equal(1, #request.logs)

    put_country("BE", { build_epoch = 1766448000 })
    request.timer.callback(true)
    assert.equal("FR", countries.of("\10\0\0\1"))
    request.timer.callback(false)
    assert.equal("BE", countries.of("\10\0\0\1"))

    os.remove(path)
    request.timer.callback(false)
    assert.matches("countries not loaded: .*No such file", request.logs[3].message)
    write("half a file")
    request.timer.callback(false)
    assert.equal("countries not loaded: " .. path .. ": not a MaxMind DB file", request.logs[4].message)
    assert.equal("BE", countries.of("\10\0\0\1"))
  end)

  it("frees at once a database that it does not use any more", function()
    local file = require "soaig.file"
    local free, freed = file.free, 0
    file.free = function(bytes)
      freed = freed + 1
      free(bytes)
    end
    finally(function() file.free = free end)

    put_country("FR")
    countries.init(path)
    countries.init_worker(path)
    assert.equal(0, freed)
    put_country("BE", { build_epoch = 1766448000 })
    request.timer.callback(false)
    assert.equal(1, freed)
    write("half a file")
    request.timer.callback(false)
    assert.equal(2, freed)
    collectgarbage()
    assert.equal("BE", countries.of("\10\0\0\1"))
  end)

  it("does not start without its database", function()
    os.remove(path)
    assert.has_error(function() countries.init(path) end)
  end)

  it("knows no country before its database is loaded", function()
    assert.is_nil(countries.of("\10\0\0\1"))
  end)

  describe("with a package of the plugin", function()
    local plugins = require "soaig.plugins"
    local real_get, real_folder, folder

    before_each(function()
      real_get, real_folder = plugins.get, plugins.folder
      folder = path .. ".d"
      os.execute("mkdir -p " .. folder)
      plugins.get = function(name) return name == "geoip" and folder and { name = name } or nil end
      plugins.folder = function() return folder end
    end)
    after_each(function()
      plugins.get, plugins.folder = real_get, real_folder
      os.execute("rm -rf " .. path .. ".d")
    end)

    it("prefers the database of the operator, then the one of the package", function()
      local image = "/opt/soaig/geoip/country.mmdb"
      assert.equal(image, countries.path(nil))
      put_country("FR")
      assert(os.rename(path, folder .. "/country.mmdb"))
      assert.equal(folder .. "/country.mmdb", countries.path(nil))
      assert.equal(folder .. "/country.mmdb", countries.path(""))
      assert.equal("/mine.mmdb", countries.path("/mine.mmdb"))
      folder = nil
      assert.equal(image, countries.path(nil))
    end)

    it("follows the installed version", function()
      put_country("FR")
      assert(os.rename(path, folder .. "/country.mmdb"))
      countries.init(nil)
      countries.init_worker(nil)
      assert.equal("FR", countries.of("\10\0\0\1"))

      folder = folder .. "/next"
      os.execute("mkdir " .. folder)
      put_country("BE", { build_epoch = 1766448000 })
      assert(os.rename(path, folder .. "/country.mmdb"))
      request.timer.callback(false)
      assert.equal("BE", countries.of("\10\0\0\1"))
    end)
  end)
end)
