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
