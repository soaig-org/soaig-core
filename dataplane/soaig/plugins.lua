--- Plugin registry and execution plans.
local engines = require "soaig.engines"
local file = require "soaig.file"
local sort = table.sort

local IMAGE_FOLDER = "/opt/soaig/plugins"

local _M = {}

-- "rewrite" runs before routing, so only global plugins can use it.
_M.PHASES = { "rewrite", "access", "header_filter", "body_filter", "log" }

-- Handlers that the current configuration may use, by name.
local registry = {}

-- Where each handler was found. A version that nobody uses any more leaves with its handler.
local folders = setmetatable({}, { __mode = "k" })

-- The ones that nginx loaded when it started, and what the control plane may add.
local own = {}
local accepts_installed, accepts_uploaded = false, false
local installed = {}

-- Versions before these call functions that left the SDK.
local OLDEST = { geoip = "0.3.0" }

local function validate(name, handler)
  if type(handler) ~= "table" then
    return nil, "handler.lua must return a table"
  end
  if handler.name ~= name then
    return nil, "handler name does not match its folder"
  end
  if type(handler.version) ~= "string" or type(handler.priority) ~= "number" then
    return nil, "version and priority are required"
  end
  for _, phase in ipairs(_M.PHASES) do
    if type(handler[phase]) == "function" then
      return true
    end
  end
  return nil, "no phase implemented"
end

--- Calls the optional function `init` of a plugin, with its folder, before it serves:
-- in the master process for the plugins of the image, whose memory the workers then
-- share. Its error refuses the plugin.
local function start(handler, folder)
  if not handler.init then
    return true
  end
  local ok, err = pcall(handler.init, folder)
  return ok, not ok and "it does not start: " .. tostring(err) or nil
end

local function is_older(version, other)
  local pattern = "^(%d+)%.(%d+)%.(%d+)"
  local left, right = { version:match(pattern) }, { other:match(pattern) }
  for i = 1, math.min(#left, #right) do
    if left[i] ~= right[i] then
      return tonumber(left[i]) < tonumber(right[i])
    end
  end
  return false
end

--- Tells about a plugin that was installed, then left behind by an update of the image:
-- it replaces the newer one, with the fixes that it lacks. Returns the version of the
-- image when that is the case.
function _M.outdated(handler, folder)
  local manifest = file.read((folder or IMAGE_FOLDER) .. "/" .. handler.name .. "/plugin.yaml")
  local bundled = manifest and ("\n" .. manifest):match("\nversion:%s*[\"']?([%w%.%-]+)")
  return bundled and is_older(handler.version, bundled) and bundled or nil
end

--- Returns the handler of a plugin, or nil and a message.
local function load_handler(name)
  local ok, handler = pcall(require, "plugins." .. name .. ".handler")
  if not ok then
    return nil, "plugin '" .. name .. "' cannot be loaded: " .. tostring(handler)
  end
  local valid, err = validate(name, handler)
  if not valid then
    return nil, "plugin '" .. name .. "' is invalid: " .. err
  end
  if OLDEST[name] and is_older(handler.version, OLDEST[name]) then
    return nil, "plugin '" .. name .. "' " .. handler.version .. " is too old for this gateway: install "
      .. OLDEST[name] .. " or later"
  end
  local folder = (package.searchpath("plugins." .. name .. ".handler", package.path) or ""):match("^(.*)/")
  folders[handler] = folder
  valid, err = start(handler, folder)
  if not valid then
    return nil, "plugin '" .. name .. "' cannot be loaded: " .. err
  end
  local newer = _M.outdated(handler)
  if newer then
    ngx.log(ngx.WARN, "the installed plugin ", name, " ", handler.version, " replaces the version ", newer,
      " of this image: update it")
  end
  return handler
end

--- Loads the allowed plugins. Raises an error when one cannot be loaded: a
-- gateway must not start with a missing security plugin. `with_installed` also allows the
-- ones that come with the configuration, and `with_uploaded` those that nobody signed.
function _M.load(names, with_installed, with_uploaded)
  local loaded = {}
  for _, name in ipairs(names) do
    local handler, err = load_handler(name)
    if not handler then
      error(err, 0)
    end
    loaded[name] = handler
  end
  registry, own, installed = loaded, loaded, {}
  accepts_installed, accepts_uploaded = with_installed, with_uploaded
end

--- Modules of a plugin that are already loaded.
local function modules_of(name)
  local prefix = "plugins." .. name .. "."
  local found = {}
  for module, value in pairs(package.loaded) do
    if type(module) == "string" and module:sub(1, #prefix) == prefix then
      found[module] = value
    end
  end
  return found
end

local function replace_modules(name, modules)
  for module in pairs(modules_of(name)) do
    package.loaded[module] = nil
  end
  for module, value in pairs(modules) do
    package.loaded[module] = value
  end
end

--- Where the agent puts a version of a plugin. An uploaded one may change without a new
-- version: the hash of its package is in the name.
local function home_of(name, wanted, folder)
  return folder .. "/plugins/" .. name .. "-" .. wanted.version .. (wanted.uploaded and "@" .. wanted.uploaded or "")
end

--- Loads a version from the folder where the agent put it. The requests in progress keep
-- the functions of the version that they started with. Returns the handler and the modules
-- that it replaced, or nil and a message.
local function load_version(name, version, home)
  local previous, search = modules_of(name), package.path
  replace_modules(name, {})
  package.path = home .. "/?.lua;" .. search
  local handler, err = load_handler(name)
  package.path = search
  if handler and handler.version ~= version then
    handler, err = nil, "plugin '" .. name .. "' has the version " .. handler.version .. " instead of " .. version
  end
  if not handler then
    replace_modules(name, previous)
    return nil, err
  end
  return handler, previous
end

--- Tells whether the control plane sends a version that calls what left the SDK, when
-- the image has one that works. Refusing it would refuse the whole configuration, and a
-- gateway that restarts after its update would serve nothing.
local function is_left_behind(name, version)
  return OLDEST[name] ~= nil and own[name] ~= nil and is_older(version, OLDEST[name])
end

--- Returns the packages that the operator accepts, or nil and a message. A configuration
-- only lists an uploaded plugin when a route needs it.
local function accepted(packages)
  local kept = {}
  for name, wanted in pairs(packages or {}) do
    if wanted.uploaded and not accepts_uploaded then
      return nil, "plugin '" .. name .. "' was sent as a file and nobody signed it: this gateway only runs it with "
        .. "\"uploaded\" in SOAIG_PLUGINS"
    end
    if wanted.uploaded or accepts_installed then
      kept[name] = wanted
    end
  end
  return kept
end

--- Makes the plugins that come with a configuration available, before it is compiled.
-- `packages` holds their versions by name. Returns a function that undoes it, or nil and a
-- message.
function _M.install(packages, folder)
  local kept, refusal = accepted(packages)
  if not kept then
    return nil, refusal
  end
  engines.reset()
  local wanted, handlers, replaced = {}, {}, {}
  -- A plugin may call require later: it must find the modules of its own version.
  local function restore_modules()
    for name, modules in pairs(replaced) do
      replace_modules(name, modules)
    end
  end
  for name, handler in pairs(own) do
    wanted[name] = handler
  end
  for name, wanted_package in pairs(kept) do
    local handler = installed[name]
    local home = home_of(name, wanted_package, folder)
    if is_left_behind(name, wanted_package.version) then
      ngx.log(ngx.WARN, "the installed plugin ", name, " ", wanted_package.version,
        " is too old for this gateway, which uses its own: install ", OLDEST[name], " or later")
      handler = own[name]
    elseif not handler or folders[handler] ~= home .. "/plugins/" .. name then
      local previous
      handler, previous = load_version(name, wanted_package.version, home)
      if not handler then
        restore_modules()
        return nil, previous
      end
      replaced[name] = previous
    end
    wanted[name], handlers[name] = handler, handler
  end
  local before, installed_before = registry, installed
  registry, installed = wanted, handlers
  return function()
    registry, installed = before, installed_before
    restore_modules()
  end
end

--- Folder of the files of a plugin.
function _M.folder(handler)
  return folders[handler]
end

function _M.get(name)
  return registry[name]
end

--- Calls the optional function `every_second` of the plugins, in each worker: there, they
-- share what they counted, or look at what changed. A failure of one does not stop the
-- others.
function _M.every_second()
  for name, handler in pairs(registry) do
    if handler.every_second then
      local ok, err = xpcall(handler.every_second, debug.traceback)
      if not ok then
        ngx.log(ngx.ERR, "plugin ", name, " failed in every_second: ", err)
      end
    end
  end
end

--- What a plugin tells the control plane, from its optional function `report`: a table of
-- lists by name, which join the activity of the gateway.
local function report_of(name, handler)
  if not handler.report then
    return {}
  end
  local ok, report = pcall(handler.report)
  if not ok then
    ngx.log(ngx.ERR, "plugin ", name, " failed in report: ", report)
  end
  return ok and type(report) == "table" and report or {}
end

function _M.reports()
  local reports = {}
  for name, handler in pairs(registry) do
    for subject, items in pairs(report_of(name, handler)) do
      reports[subject] = items
    end
  end
  return reports
end

function _M.versions()
  local versions = {}
  for name, handler in pairs(registry) do
    versions[name] = handler.version
  end
  return versions
end

local function prepare(handler, binding)
  if not binding.config then
    return nil
  end
  local config = binding.config
  if handler.prepare then
    -- An error of a plugin refuses the configuration, as an invalid one does.
    local completed, prepared, err = pcall(handler.prepare, config)
    if not completed or not prepared then
      return nil, completed and err or prepared or "invalid configuration"
    end
    config = prepared
  end
  config._id = binding.id
  return config
end

local function compile_entry(entry, prepared)
  local handler = registry[entry.plugin]
  if not handler then
    return nil, "plugin '" .. tostring(entry.plugin) .. "' is not allowed on this node"
  end

  -- The same binding is resolved into many routes: prepare it once.
  local function config_of(binding)
    if not binding then
      return nil
    end
    local config = binding.id and prepared[binding.id]
    if config then
      return config
    end
    local err
    config, err = prepare(handler, binding)
    if err then
      return nil, "plugin '" .. entry.plugin .. "': " .. err
    end
    if binding.id then
      prepared[binding.id] = config
    end
    return config
  end

  local config, err = config_of(entry.default)
  if err then
    return nil, err
  end
  local by_consumer
  for consumer_id, binding in pairs(entry.consumers or {}) do
    by_consumer = by_consumer or {}
    by_consumer[consumer_id], err = config_of(binding)
    if err then
      return nil, err
    end
  end
  return {
    name = entry.plugin,
    handler = handler,
    priority = entry.priority or handler.priority,
    config = config,
    by_consumer = by_consumer,
  }
end

--- Adds to `needed` the names of the secrets that these entries, once compiled, need.
-- A plugin tells them with an optional function, secrets(config).
function _M.collect_secrets(entries, prepared, needed)
  for _, entry in ipairs(entries or {}) do
    local handler = registry[entry.plugin]
    if handler.secrets then
      local bindings = { entry.default }
      for _, binding in pairs(entry.consumers or {}) do
        bindings[#bindings + 1] = binding
      end
      for _, binding in pairs(bindings) do
        for _, name in ipairs(handler.secrets(prepared[binding.id])) do
          needed[name] = true
        end
      end
    end
  end
end

--- Compiles resolved plugin entries into one ordered list per phase.
function _M.compile(entries, prepared)
  local compiled = {}
  for i, entry in ipairs(entries or {}) do
    local item, err = compile_entry(entry, prepared or {})
    if not item then
      return nil, err
    end
    compiled[i] = item
  end
  sort(compiled, function(a, b)
    if a.priority ~= b.priority then
      return a.priority > b.priority
    end
    return a.name < b.name
  end)

  local plan = {}
  for _, phase in ipairs(_M.PHASES) do
    local steps
    for _, item in ipairs(compiled) do
      local run = item.handler[phase]
      if run then
        steps = steps or {}
        steps[#steps + 1] = {
          name = item.name,
          run = run,
          config = item.config,
          by_consumer = item.by_consumer,
        }
      end
    end
    plan[phase] = steps
  end
  return plan
end

return _M
