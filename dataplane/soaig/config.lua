--- Active configuration of the node: loading, validation and hot swap.
--
-- The snapshot is a local file, written by soaig-agent or by hand in
-- standalone mode. A reload is requested on the control socket: one worker
-- validates the new file, puts it in the place of the previous one, then bumps a
-- generation in shared memory and every worker swaps its own copy. A request keeps the snapshot it started with.
local cjson = require "cjson.safe"
local engines = require "soaig.engines"
local file = require "soaig.file"
local health = require "soaig.health"
local plugins = require "soaig.plugins"
local snapshot = require "soaig.snapshot"

local _M = {}

local GENERATION = "generation"
local LAST_ERROR = "last_error"
local APPLIED_VERSION = "applied_version"
local POLL_SECONDS = 0.25
local APPLY_TIMEOUT_SECONDS = 15

-- An empty list stays a list when a plugin encodes a part of its configuration.
local json = cjson.new()
json.decode_array_with_array_mt(true)

local current
local loaded_generation = -1

local function path()
  return os.getenv("SOAIG_SNAPSHOT") or "/var/lib/soaig/snapshot.json"
end

--- Where the gateway keeps its files.
function _M.folder()
  return path():match("^(.*)/") or "."
end

--- Where the agent puts a new snapshot. Until it is known to be good, the previous file
-- stays: a restart at any time finds a configuration that works.
local function candidate()
  return path() .. ".next"
end

--- Reads and compiles a snapshot file, the active one by default, without activating it.
function _M.read(name)
  local content, err = file.read(name or path())
  if not content then
    return nil, err
  end
  local document
  document, err = json.decode(content)
  if not document then
    return nil, "invalid JSON: " .. err
  end
  if type(document) ~= "table" then
    return nil, "unsupported snapshot format"
  end
  local undo
  undo, err = plugins.install(document.installed_plugins, _M.folder())
  if not undo then
    return nil, err
  end
  local built
  built, err = snapshot.build(document)
  if not built then
    undo()
  end
  return built, err
end

--- Returns the active snapshot, or nil before the first one is loaded.
function _M.current()
  return current
end

local function applied_key(worker)
  return "applied:" .. worker
end

--- Loads the file into this process. Keeps the previous snapshot on error.
function _M.load()
  local dict = ngx.shared.soaig_control
  local generation = dict:get(GENERATION) or 0
  local built, err = _M.read()
  loaded_generation = generation
  if not built then
    return nil, err
  end
  health.sync(built)
  current = built
  return built
end

local function mark_applied()
  if current then
    ngx.shared.soaig_control:set(applied_key(ngx.worker.id()), loaded_generation)
  end
end

local function poll(premature)
  if premature then
    return
  end
  local generation = ngx.shared.soaig_control:get(GENERATION) or 0
  if generation ~= loaded_generation then
    local built, err = _M.load()
    if built then
      ngx.log(ngx.NOTICE, "snapshot ", built.version, " applied")
    else
      ngx.log(ngx.ERR, "snapshot rejected, keeping the previous one: ", err)
    end
    mark_applied()
  end
end

--- Loads the first snapshot in the master process, so that workers fork with it.
function _M.init()
  local built, err = _M.load()
  if not built then
    ngx.log(ngx.WARN, "starting without configuration: ", err)
    return
  end
  engines.apply()
  ngx.shared.soaig_control:set(APPLIED_VERSION, built.version)
end

--- Starts watching for new generations in a worker.
function _M.init_worker()
  -- A worker respawned after a crash forks from a master that still holds the
  -- snapshot read at startup.
  if (ngx.shared.soaig_control:get(GENERATION) or 0) ~= loaded_generation then
    poll()
  end
  mark_applied()
  assert(ngx.timer.every(POLL_SECONDS, poll))
end

local function all_applied(generation)
  local dict = ngx.shared.soaig_control
  for worker = 0, ngx.worker.count() - 1 do
    if (dict:get(applied_key(worker)) or -1) < generation then
      return false
    end
  end
  return true
end

--- Validates the new snapshot, or the active file when there is none, and keeps it.
-- The third result is true when the file is good and may be tried again.
local function accept()
  local name = candidate()
  local found = io.open(name)
  if not found then
    return _M.read()
  end
  found:close()
  local built, err = _M.read(name)
  if not built then
    return nil, err
  end
  local renamed
  renamed, err = os.rename(name, path())
  if not renamed then
    return nil, err, true
  end
  return built
end

--- Validates the new snapshot, activates it on every worker and waits for them.
-- The third result is true when the file is good and may be tried again.
function _M.reload()
  local dict = ngx.shared.soaig_control
  local built, err, again = accept()
  if not built then
    dict:set(LAST_ERROR, err)
    return nil, err, again
  end
  engines.apply()
  local generation = dict:incr(GENERATION, 1, 0)
  local deadline = ngx.now() + APPLY_TIMEOUT_SECONDS
  while not all_applied(generation) do
    if ngx.now() > deadline then
      err = "some workers did not apply the snapshot in time"
      dict:set(LAST_ERROR, err)
      return nil, err, true
    end
    ngx.sleep(0.05)
    ngx.update_time()
  end
  dict:set(APPLIED_VERSION, built.version)
  dict:delete(LAST_ERROR)
  return built
end

--- Version of the last snapshot that every worker runs. During a reload, the
-- worker that answers may be ahead of the others.
function _M.applied_version()
  return ngx.shared.soaig_control:get(APPLIED_VERSION) or 0
end

function _M.last_error()
  return ngx.shared.soaig_control:get(LAST_ERROR)
end

return _M
