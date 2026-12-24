--- Plugin registry and execution plans.
local file = require "soaig.file"
local sort = table.sort

local IMAGE_FOLDER = "/opt/soaig/plugins"

local _M = {}

-- "rewrite" runs before routing, so only global plugins can use it.
_M.PHASES = { "rewrite", "access", "header_filter", "body_filter", "log" }

local registry = {}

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

--- Loads the allowed plugins. Raises an error when one cannot be loaded: a
-- gateway must not start with a missing security plugin.
function _M.load(names)
  local loaded = {}
  for _, name in ipairs(names) do
    local ok, handler = pcall(require, "plugins." .. name .. ".handler")
    if not ok then
      error("plugin '" .. name .. "' cannot be loaded: " .. tostring(handler), 0)
    end
    local valid, err = validate(name, handler)
    if not valid then
      error("plugin '" .. name .. "' is invalid: " .. err, 0)
    end
    local newer = _M.outdated(handler)
    if newer then
      ngx.log(ngx.WARN, "the installed plugin ", name, " ", handler.version, " replaces the version ", newer,
        " of this image: update it")
    end
    loaded[name] = handler
  end
  registry = loaded
end

function _M.get(name)
  return registry[name]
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
