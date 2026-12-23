--- Countries of the addresses, from a database in the MaxMind DB format. The file
-- can be replaced without a restart.
local file = require "soaig.file"
local mmdb = require "soaig.mmdb"

local _M = {}

local SCAN_SECONDS = 60
local MAPPED = ("\0"):rep(10) .. "\255\255"

-- The database in use: { signature, database, codes }, where `codes` holds the
-- country of the records already read. There are a few hundred of them.
local current

--- Country of a record. MaxMind and DB-IP write country.iso_code, IPinfo country_code.
local function code_of(record)
  local country = record.country
  return type(country) == "table" and country.iso_code or record.country_code
end

--- Loads the file if it changed. Returns nil and a message when it cannot be used:
-- the previous one then stays.
local function load(path)
  local signature, err = file.signature(path)
  if not signature then
    return nil, err
  end
  if current and current.signature == signature then
    return true
  end
  local content
  content, err = file.read(path)
  if not content then
    return nil, err
  end
  local database
  database, err = mmdb.open(content)
  if not database then
    return nil, path .. ": " .. err
  end
  current = { signature = signature, database = database, codes = {} }
  ngx.log(ngx.NOTICE, "countries loaded from ", path, ", built on ", os.date("!%Y-%m-%d", database.built_at))
  return true
end

--- Country of an address of 4 or 16 bytes, as two letters, or nil when it is unknown.
function _M.of(address)
  if not current then
    return nil
  end
  if #address == 16 and address:sub(1, 12) == MAPPED then
    -- ::ffff:192.0.2.1 is the IPv4 address 192.0.2.1.
    address = address:sub(13)
  end
  local record = current.database:find(address)
  if not record then
    return nil
  end
  local code = current.codes[record]
  if code == nil then
    code = code_of(current.database:read(record)) or false
    current.codes[record] = code
  end
  return code or nil
end

--- Reads the database in the master process, whose memory the workers share. A
-- gateway must not start without the countries that it has to refuse.
function _M.init(path)
  if path then
    assert(load(path))
  end
end

function _M.init_worker(path)
  if path then
    assert(ngx.timer.every(SCAN_SECONDS, function(premature)
      if premature then
        return
      end
      local ok, err = load(path)
      if not ok then
        ngx.log(ngx.ERR, "countries not loaded: ", err)
      end
    end))
  end
end

return _M
