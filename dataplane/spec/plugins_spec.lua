local plugins = require "soaig.plugins"

local function provide(name, handler)
  package.loaded["plugins." .. name .. ".handler"] = handler
end

local function handler(name, priority, extra)
  local h = { name = name, version = "1.0.0", priority = priority, access = function() end }
  for key, value in pairs(extra or {}) do
    h[key] = value
  end
  return h
end

describe("plugins.load", function()
  after_each(function()
    for _, name in ipairs({ "t-one", "t-two" }) do
      provide(name, nil)
    end
  end)

  it("registers valid plugins", function()
    provide("t-one", handler("t-one", 1))
    plugins.load({ "t-one" })
    assert.equal("t-one", plugins.get("t-one").name)
    assert.same({ ["t-one"] = "1.0.0" }, plugins.versions())
    assert.is_nil(plugins.get("t-two"))
  end)

  it("refuses to start with an unusable plugin", function()
    assert.error_matches(function() plugins.load({ "t-missing" }) end, "'t%-missing' cannot be loaded")
    for message, bad in pairs({
      ["must return a table"] = true,
      ["does not match its folder"] = { name = "other" },
      ["version and priority are required"] = { name = "t-one", version = "1" },
      ["no phase implemented"] = { name = "t-one", version = "1", priority = 1 },
    }) do
      provide("t-one", bad)
      assert.error_matches(function() plugins.load({ "t-one" }) end, message)
    end
  end)

  it("starts a plugin with its folder, and refuses one that does not start", function()
    local folder
    provide("t-one", handler("t-one", 1, { init = function(given) folder = given end }))
    plugins.load({ "t-one" })
    assert.equal(plugins.folder(plugins.get("t-one")), folder)
    provide("t-one", handler("t-one", 1, { init = function() error("no database", 0) end }))
    assert.error_matches(function() plugins.load({ "t-one" }) end, "'t%-one' cannot be loaded: it does not start: no database")
  end)

  it("refuses a version that calls what left the SDK", function()
    provide("geoip", handler("geoip", 1, { version = "0.2.9" }))
    finally(function() provide("geoip", nil) end)
    assert.error_matches(function() plugins.load({ "geoip" }) end, "'geoip' 0.2.9 is too old for this gateway: install 0.3.0 or later")
  end)
end)

describe("plugins beside the requests", function()
  local request

  before_each(function()
    request = helpers.request()
  end)
  after_each(function()
    provide("t-one", nil)
    provide("t-two", nil)
    plugins.load({})
    helpers.reset()
  end)

  it("calls them every second, and goes on when one fails", function()
    local calls = 0
    provide("t-one", handler("t-one", 1, { every_second = function() error("broken") end }))
    provide("t-two", handler("t-two", 1, { every_second = function() calls = calls + 1 end }))
    provide("t-three", handler("t-three", 1))
    finally(function() provide("t-three", nil) end)
    plugins.load({ "t-one", "t-two", "t-three" })
    plugins.every_second()
    assert.equal(1, calls)
    assert.matches("plugin t%-one failed in every_second: .*broken", request.logs[1].message)
  end)

  it("joins what they report", function()
    provide("t-one", handler("t-one", 1, { report = function() return { visits = { 1 }, pages = { 2 } } end }))
    provide("t-two", handler("t-two", 1, { report = function() error("broken") end }))
    provide("t-three", handler("t-three", 1, { report = function() return "nothing" end }))
    finally(function() provide("t-three", nil) end)
    provide("t-four", handler("t-four", 1))
    finally(function() provide("t-four", nil) end)
    plugins.load({ "t-one", "t-two", "t-three", "t-four" })
    assert.same({ visits = { 1 }, pages = { 2 } }, plugins.reports())
    assert.equal(1, #request.logs)
    assert.matches("plugin t%-two failed in report: .*broken", request.logs[1].message)
  end)
end)

describe("plugins.outdated", function()
  local folder

  before_each(function()
    folder = os.tmpname()
    os.remove(folder)
    os.execute("mkdir -p " .. folder .. "/t-one")
  end)

  after_each(function()
    os.execute("rm -r " .. folder)
  end)

  local function bundle(manifest)
    local output = assert(io.open(folder .. "/t-one/plugin.yaml", "w"))
    output:write(manifest)
    output:close()
  end

  it("compares an installed plugin with the one of the image", function()
    for version, expected in pairs({
      ["1.0.0"] = false, ["0.9.9"] = false, ["1.0.1"] = "1.0.1", ["1.10.0"] = "1.10.0", ["2.0.0"] = "2.0.0",
    }) do
      bundle("name: t-one\nversion: " .. version .. "\n")
      assert.equal(expected or nil, plugins.outdated(handler("t-one", 1), folder))
    end
  end)

  it("says nothing of a plugin that the image does not have, or without a clear version", function()
    assert.is_nil(plugins.outdated(handler("t-one", 1), folder))
    bundle("name: t-one\n")
    assert.is_nil(plugins.outdated(handler("t-one", 1), folder))
    bundle("version: next\n")
    assert.is_nil(plugins.outdated(handler("t-one", 1), folder))
  end)
end)

describe("plugins.install", function()
  local folder

  local function put(name, version, content, hash)
    local dir = folder .. "/plugins/" .. name .. "-" .. version .. (hash and "@" .. hash or "") .. "/plugins/" .. name
    os.execute("mkdir -p " .. dir)
    local output = assert(io.open(dir .. "/handler.lua", "w"))
    output:write(content or ([[
      local part = require "plugins.t-one.part"
      return { name = "t-one", version = "%s", priority = 1, access = function() return part end }
    ]]):format(version))
    output:close()
    output = assert(io.open(dir .. "/part.lua", "w"))
    output:write("return '" .. version .. "'")
    output:close()
  end

  before_each(function()
    folder = os.tmpname()
    os.remove(folder)
    provide("t-one", handler("t-one", 1))
    provide("t-two", handler("t-two", 1))
    plugins.load({ "t-one", "t-two" }, true)
  end)

  after_each(function()
    provide("t-one", nil)
    provide("t-two", nil)
    package.loaded["plugins.t-one.part"] = nil
    os.execute("rm -rf " .. folder)
  end)

  it("keeps its own plugin when the installed one calls what left the SDK", function()
    local request = helpers.request()
    provide("geoip", handler("geoip", 1, { version = "0.3.0" }))
    finally(function() provide("geoip", nil) end)
    plugins.load({ "geoip" }, true)
    assert.is_function(plugins.install({ geoip = { version = "0.2.0" } }, folder))
    assert.equal("0.3.0", plugins.get("geoip").version)
    assert.matches("the installed plugin geoip 0.2.0 is too old for this gateway", request.logs[1].message)
  end)

  it("replaces a plugin, changes its version, and gives the first one back", function()
    put("t-one", "2.0.0")
    put("t-one", "3.0.0")
    local search = package.path
    assert.is_function(plugins.install({ ["t-one"] = { version = "2.0.0" } }, folder))
    assert.same({ ["t-one"] = "2.0.0", ["t-two"] = "1.0.0" }, plugins.versions())
    local second = plugins.get("t-one")
    assert.equal("2.0.0", second.access())

    assert.is_function(plugins.install({ ["t-one"] = { version = "2.0.0" } }, folder))
    assert.equal(second, plugins.get("t-one"))

    assert.is_function(plugins.install({ ["t-one"] = { version = "3.0.0" } }, folder))
    assert.equal("3.0.0", plugins.get("t-one").access())
    assert.equal("2.0.0", second.access())
    assert.equal(folder .. "/plugins/t-one-2.0.0/plugins/t-one", plugins.folder(second))
    assert.equal(folder .. "/plugins/t-one-3.0.0/plugins/t-one", plugins.folder(plugins.get("t-one")))
    assert.equal(search, package.path)

    assert.is_function(plugins.install(nil, folder))
    assert.equal("1.0.0", plugins.versions()["t-one"])
  end)

  it("undoes a change", function()
    put("t-one", "2.0.0")
    local undo = plugins.install({ ["t-one"] = { version = "2.0.0" } }, folder)
    undo()
    assert.equal("1.0.0", plugins.versions()["t-one"])
    assert.equal("1.0.0", require("plugins.t-one.handler").version)
  end)

  it("undoes the first plugins when the next one cannot be loaded", function()
    for _, name in ipairs({ "t-one", "t-two" }) do
      local content = "return { name = '" .. name .. "', version = '2.0.0', priority = 1, access = function() end }"
      put(name, "2.0.0", content)
      put(name, "3.0.0", "error('broken')")
    end
    for broken, other in pairs({ ["t-one"] = "t-two", ["t-two"] = "t-one" }) do
      local packages = { [broken] = { version = "3.0.0" }, [other] = { version = "2.0.0" } }
      assert.is_nil(plugins.install(packages, folder))
      assert.equal("1.0.0", require("plugins." .. other .. ".handler").version)
    end
  end)

  it("keeps what runs when a version cannot be loaded", function()
    put("t-one", "2.0.0", "return { name = 't-one', version = '1.9.0', priority = 1, access = function() end }")
    put("t-one", "3.0.0", "error('broken')")
    put("t-one", "4.0.0", "return {}")
    for version, message in pairs({
      ["2.0.0"] = "has the version 1.9.0 instead of 2.0.0", ["3.0.0"] = "broken", ["4.0.0"] = "is invalid",
    }) do
      local undo, err = plugins.install({ ["t-one"] = { version = version } }, folder)
      assert.is_nil(undo)
      assert.matches(message, err, 1, true)
      assert.equal("1.0.0", plugins.versions()["t-one"])
      assert.equal("1.0.0", require("plugins.t-one.handler").version)
    end
  end)

  it("loads an uploaded plugin again when its file changes, without a new version", function()
    plugins.load({ "t-one" }, false, true)
    for _, hash in ipairs({ "aa", "bb" }) do
      put("t-one", "2.0.0", "return { name = 't-one', version = '2.0.0', priority = 1, access = function() return '"
        .. hash .. "' end }", hash)
    end
    for _, hash in ipairs({ "aa", "bb", "aa" }) do
      assert.is_function(plugins.install({ ["t-one"] = { version = "2.0.0", uploaded = hash } }, folder))
      assert.equal(hash, plugins.get("t-one").access())
    end
  end)

  it("refuses an uploaded plugin unless the operator accepts them", function()
    put("t-one", "2.0.0", nil, "aa")
    local undo, err = plugins.install({ ["t-one"] = { version = "2.0.0", uploaded = "aa" } }, folder)
    assert.is_nil(undo)
    assert.equal("plugin 't-one' was sent as a file and nobody signed it: this gateway only runs it with "
      .. '"uploaded" in SOAIG_PLUGINS', err)
    assert.equal("1.0.0", plugins.versions()["t-one"])
  end)

  it("leaves out what the operator does not allow", function()
    plugins.load({ "t-one" })
    assert.is_function(plugins.install({ ["t-one"] = { version = "2.0.0" } }, folder))
    assert.same({ ["t-one"] = "1.0.0" }, plugins.versions())
  end)
end)

describe("plugins.compile", function()
  local prepared_count

  before_each(function()
    prepared_count = 0
    provide("t-one", handler("t-one", 1, { log = function() end }))
    provide("t-two", handler("t-two", 2, {
      prepare = function(config)
        prepared_count = prepared_count + 1
        if config.bad == "message" then
          return nil, "is bad"
        end
        if config.bad == "crash" then
          error("no such option", 0)
        end
        return not config.bad and { ready = config.value } or nil
      end,
    }))
    plugins.load({ "t-one", "t-two" })
  end)

  it("orders steps by priority, in each phase", function()
    local plan = plugins.compile({
      { plugin = "t-one", default = { id = "1", config = {} } },
      { plugin = "t-two", default = { id = "2", config = { value = 5 } } },
    })
    assert.equal(2, #plan.access)
    assert.equal("t-two", plan.access[1].name)
    assert.same({ ready = 5, _id = "2" }, plan.access[1].config)
    assert.equal("t-one", plan.log[1].name)
    assert.is_nil(plan.body_filter)
  end)

  it("lets a binding change the order, in every phase", function()
    local plan = plugins.compile({
      { plugin = "t-one", priority = 3, default = { config = {} } },
      { plugin = "t-two", default = { config = {} } },
    })
    assert.equal("t-one", plan.access[1].name)
    assert.equal("t-two", plan.access[2].name)
  end)

  it("orders equal priorities by name", function()
    provide("t-two", handler("t-two", 1))
    plugins.load({ "t-one", "t-two" })
    local plan = plugins.compile({
      { plugin = "t-two", default = { config = {} } },
      { plugin = "t-one", default = { config = {} } },
    })
    assert.equal("t-one", plan.access[1].name)
  end)

  it("prepares a binding once, whatever the number of routes", function()
    local cache = {}
    local entry = { plugin = "t-two", default = { id = "2", config = {} }, consumers = { c1 = { id = "3", config = {} } } }
    local first = plugins.compile({ entry }, cache)
    local second = plugins.compile({ entry }, cache)
    assert.equal(first.access[1].config, second.access[1].config)
    assert.equal("3", first.access[1].by_consumer.c1._id)
    assert.equal(2, prepared_count)
  end)

  it("accepts a plugin limited to some consumers", function()
    local plan = plugins.compile({ { plugin = "t-one", consumers = { c1 = { id = "3", config = { a = 1 } } } } })
    assert.is_nil(plan.access[1].config)
    assert.equal(1, plan.access[1].by_consumer.c1.a)
  end)

  it("ignores a binding without configuration", function()
    local plan = plugins.compile({ { plugin = "t-one", default = { id = "4" } } })
    assert.is_nil(plan.access[1].config)
  end)

  it("reports what is wrong", function()
    local cases = {
      { { plugin = "t-none" }, "plugin 't-none' is not allowed on this node" },
      { { plugin = "t-two", default = { config = { bad = "message" } } }, "plugin 't-two': is bad" },
      { { plugin = "t-two", default = { config = { bad = true } } }, "plugin 't-two': invalid configuration" },
      { { plugin = "t-two", default = { config = { bad = "crash" } } }, "plugin 't-two': no such option" },
      { { plugin = "t-two", consumers = { c = { config = { bad = true } } } }, "plugin 't-two': invalid configuration" },
    }
    for _, case in ipairs(cases) do
      local plan, err = plugins.compile({ case[1] })
      assert.is_nil(plan)
      assert.equal(case[2], err)
    end
  end)
end)
