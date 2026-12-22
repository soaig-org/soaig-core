--- Secrets that plugins present to other services, read from a folder of the
-- gateway: one file for each, <workspace>/<name>. A workspace never sees the ones
-- of another. Changes are picked up without a restart.
local file = require "soaig.file"

local _M = {}

local SCAN_SECONDS = 10

-- By "workspace/name".
local loaded = {}

--- Reads the folder again. A file that cannot be read keeps its last value.
function _M.scan(root)
  local seen = {}
  for _, path in ipairs(file.glob(root .. "/*/*")) do
    local key = path:match("([^/]+/[^/]+)$")
    local content, err = file.read(path)
    if content then
      -- Editors and "echo" end a file with a new line.
      seen[key] = content:match("^(.-)%s*$")
    else
      ngx.log(ngx.ERR, "secret not read: ", err)
      seen[key] = loaded[key]
    end
  end
  loaded = seen
end

--- Value of a secret, or nil when it is missing or empty.
function _M.get(workspace, name)
  local value = loaded[workspace .. "/" .. name]
  return value ~= "" and value or nil
end

function _M.init(root)
  if root then
    _M.scan(root)
  end
end

function _M.init_worker(root)
  if root then
    assert(ngx.timer.every(SCAN_SECONDS, function(premature)
      if not premature then
        _M.scan(root)
      end
    end))
  end
end

return _M
