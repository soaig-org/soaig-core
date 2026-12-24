describe("config", function()
  local config, file, getenv

  local function write(content)
    local f = assert(io.open(file, "w"))
    f:write(content)
    f:close()
  end

  before_each(function()
    helpers.reset()
    file = os.tmpname()
    getenv = os.getenv
    os.getenv = function(name) -- luacheck: ignore
      return name == "SOAIG_SNAPSHOT" and file or getenv(name)
    end
    config = helpers.fresh("soaig.config")
  end)

  after_each(function()
    os.getenv = getenv -- luacheck: ignore
    os.remove(file)
    os.execute("rm -rf " .. file .. ".next")
    helpers.reset()
  end)

  --- Plays the single worker of the test process.
  local function start(options)
    options = options or {}
    local request = helpers.request(options)
    request.worker = { id = function() return 0 end, count = function() return options.workers or 1 end }
    config.init()
    config.init_worker()
    request.sleep = function() request.timer.callback(false) end
    return request
  end

  it("starts without configuration", function()
    os.remove(file)
    local request = start()
    assert.is_nil(config.current())
    assert.matches("starting without configuration", request.logs[1].message)
  end)

  it("loads the file at startup", function()
    write('{"format":1,"version":4}')
    start()
    assert.equal(4, config.current().version)
  end)

  it("keeps empty lists as lists", function()
    write('{"format":1,"version":4,"consumers":{"c1":{"groups":[]}}}')
    start()
    assert.equal('{"groups":[]}', require("cjson.safe").encode(config.current().consumers.c1))
  end)

  it("tells which programs it needs, only for a good configuration", function()
    local applied = stub(require "soaig.engines", "apply")
    write('{"format":1,"version":4}')
    start()
    assert.stub(applied).was_called(1)
    write('{"format":1,"version":5}')
    assert.is_truthy(config.reload())
    assert.stub(applied).was_called(2)
    write("{")
    assert.is_nil(config.reload())
    assert.stub(applied).was_called(2)
    applied:revert()
  end)

  it("swaps to a new version on reload", function()
    write('{"format":1,"version":4}')
    start()
    write('{"format":1,"version":5}')
    assert.equal(5, config.reload().version)
    assert.equal(5, config.current().version)
    assert.equal(5, config.applied_version())
    assert.is_nil(config.last_error())
  end)

  it("refuses a plugin that is not in its folder, and keeps the plugins of a bad snapshot out", function()
    local plugins = require "soaig.plugins"
    plugins.load({}, true)
    write('{"format":1,"version":4}')
    start()
    write('{"format":1,"version":5,"installed_plugins":{"t-gone":{"version":"1.0.0"}}}')
    local built, err = config.reload()
    assert.is_nil(built)
    assert.matches("'t%-gone' cannot be loaded", err)

    local undone = false
    local install = plugins.install
    plugins.install = function() return function() undone = true end end
    write('{"format":9,"version":6}')
    assert.is_nil(config.reload())
    plugins.install = install
    assert.is_true(undone)
    write("3")
    assert.equal("unsupported snapshot format", select(2, config.reload()))
    assert.equal(4, config.current().version)
  end)

  it("keeps the previous version when the file is invalid", function()
    write('{"format":1,"version":4}')
    start()
    write("{")
    local built, err, again = config.reload()
    assert.is_nil(built)
    assert.matches("^invalid JSON", err)
    assert.is_nil(again)
    assert.equal(err, config.last_error())
    assert.equal(4, config.current().version)
    write('{"format":1,"version":6}')
    config.reload()
    assert.is_nil(config.last_error())
  end)

  local function propose(content)
    local active = file
    file = active .. ".next"
    write(content)
    file = active
  end

  it("puts a new snapshot in the place of the previous one, once it is good", function()
    write('{"format":1,"version":4}')
    start()
    propose("{")
    assert.is_nil(config.reload())
    -- What a restart would load.
    assert.equal(4, config.read().version)
    propose('{"format":1,"version":5}')
    assert.equal(5, config.reload().version)
    assert.equal(5, config.current().version)
    assert.equal(5, config.read().version)
    assert.is_nil(io.open(file .. ".next"))
  end)

  it("may try again when the new snapshot cannot take its place", function()
    write('{"format":1,"version":4}')
    start()
    propose('{"format":1,"version":5}')
    local rename = os.rename
    os.rename = function() return nil, "no space" end -- luacheck: ignore
    local built, err, again = config.reload()
    os.rename = rename -- luacheck: ignore
    assert.is_nil(built)
    assert.equal("no space", err)
    assert.is_true(again)
    assert.equal(4, config.current().version)
    assert.equal(4, config.read().version)
  end)

  it("reports workers that do not follow", function()
    write('{"format":1,"version":4}')
    local time = 0
    start({ workers = 2, now = function() time = time + 5 return time end })
    local built, err, again = config.reload()
    assert.is_nil(built)
    assert.matches("did not apply", err)
    assert.is_true(again)
    -- One worker may be ahead: the node still runs the previous version.
    assert.equal(4, config.applied_version())
  end)

  it("ignores a file that became invalid after its validation", function()
    write('{"format":1,"version":4}')
    local request = start()
    write("{")
    ngx.shared.soaig_control:incr("generation", 1, 0)
    request.timer.callback(false)
    assert.equal(4, config.current().version)
    assert.matches("keeping the previous one", request.logs[1].message)
  end)

  it("does nothing when the worker stops", function()
    write('{"format":1,"version":4}')
    local request = start()
    ngx.shared.soaig_control:incr("generation", 1, 0)
    write('{"format":1,"version":5}')
    request.timer.callback(true)
    assert.equal(4, config.current().version)
  end)

  it("catches up when a worker starts late", function()
    write('{"format":1,"version":4}')
    helpers.request()
    config.init()
    write('{"format":1,"version":5}')
    ngx.shared.soaig_control:incr("generation", 1, 0)
    ngx.worker = { id = function() return 0 end, count = function() return 1 end }
    config.init_worker()
    assert.equal(5, config.current().version)
  end)

  it("reads the default path", function()
    os.getenv = getenv -- luacheck: ignore
    local built, err = config.read()
    assert.is_nil(built)
    assert.matches("/var/lib/soaig/snapshot.json", err)
  end)
end)
