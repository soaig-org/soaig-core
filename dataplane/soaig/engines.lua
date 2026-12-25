--- Programs that plugins run beside nginx, such as the rules of the WAF. soaig-engines
-- starts the ones of the active configuration, and stops the others.
local _M = {}

local FOLDER = "/tmp/soaig"

-- Folders of the plugins whose program the configuration being read needs, by identifier.
local wanted = {}

function _M.reset()
  wanted = {}
end

--- Asks for the program of a version of a plugin. Returns its socket. The image and a package
-- may hold the same version: each folder has its own program, for the day one of them leaves.
function _M.want(name, version, folder)
  local id = ("%s-%s-%08x"):format(name, version, ngx.crc32_short(folder))
  wanted[id] = folder
  return FOLDER .. "/" .. id .. ".sock"
end

--- Tells soaig-engines which programs the configuration needs, once it is known to be good.
function _M.apply(pipe_name)
  -- Opened for reading too, so that it never waits for a reader.
  local pipe = io.open(pipe_name or FOLDER .. "/engines", "r+")
  if not pipe then
    return
  end
  local line = {}
  for id, folder in pairs(wanted) do
    line[#line + 1] = id .. " " .. folder
  end
  pipe:write(table.concat(line, " "), "\n")
  pipe:close()
end

return _M
