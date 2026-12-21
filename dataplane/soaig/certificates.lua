--- Certificates by host name, read from a folder of the gateway.
-- Each subfolder holds tls.crt and tls.key, as Kubernetes mounts them. The names
-- come from the certificate itself. Changes are picked up without a restart.
local ffi = require "ffi"
local file = require "soaig.file"
local ssl = require "ngx.ssl"
local pkey = require "resty.openssl.pkey"
local x509 = require "resty.openssl.x509"

local _M = {}

local SCAN_SECONDS = 10

ffi.cdef [[
typedef struct { size_t count; char **paths; char reserved[128]; } soaig_glob_t;
int glob(const char *pattern, int flags, void *on_error, soaig_glob_t *result);
void globfree(soaig_glob_t *result);
]]

-- By folder: { source, chain, key, names }.
local loaded = {}
-- By host name, with wildcards written "*.example.com".
local by_name = {}

local function folders(root)
  local result = ffi.new("soaig_glob_t")
  local found = {}
  if ffi.C.glob(root .. "/*/tls.crt", 0, nil, result) == 0 then
    for i = 0, tonumber(result.count) - 1 do
      found[#found + 1] = ffi.string(result.paths[i]):match("^(.*)/tls%.crt$")
    end
  end
  ffi.C.globfree(result)
  return found
end

local function names_of(certificate)
  local names = {}
  local alternatives = certificate:get_subject_alt_name()
  if alternatives then
    for kind, value in alternatives:each() do
      if kind == "DNS" then
        names[#names + 1] = value:lower()
      end
    end
  end
  return names
end

local function parse(certificate_text, key_text)
  local certificate, err = x509.new(certificate_text)
  if not certificate then
    return nil, err
  end
  local key
  key, err = pkey.new(key_text)
  if not key then
    return nil, err
  end
  if not certificate:check_private_key(key) then
    return nil, "tls.key does not match tls.crt"
  end
  local chain
  chain, err = ssl.parse_pem_cert(certificate_text)
  if not chain then
    return nil, err
  end
  local private
  private, err = ssl.parse_pem_priv_key(key_text)
  if not private then
    return nil, err
  end
  return { chain = chain, key = private, names = names_of(certificate) }
end

--- Text of both files of a folder, or nil and a message.
local function read_pair(folder)
  local certificate, err = file.read(folder .. "/tls.crt")
  if not certificate then
    return nil, err
  end
  local key
  key, err = file.read(folder .. "/tls.key")
  if not key then
    return nil, err
  end
  return { certificate = certificate, key = key }
end

--- Entry of a folder. `known` is the previous one, kept when the files are
-- unchanged or unusable.
local function load_folder(folder, known)
  local pair, err = read_pair(folder)
  if not pair then
    ngx.log(ngx.ERR, "certificate not read: ", err)
    return known
  end
  local source = pair.certificate .. pair.key
  if known and known.source == source then
    return known
  end
  local entry
  entry, err = parse(pair.certificate, pair.key)
  if not entry then
    ngx.log(ngx.ERR, "certificate ", folder, " refused: ", err)
    return known
  end
  entry.source = source
  ngx.log(ngx.NOTICE, "certificate ", folder, " loaded for ", table.concat(entry.names, ", "))
  return entry
end

--- Reads the folder again. A broken certificate never replaces a good one.
function _M.scan(root)
  local seen, names = {}, {}
  for _, folder in ipairs(folders(root)) do
    local entry = load_folder(folder, loaded[folder])
    seen[folder] = entry
    for _, name in ipairs(entry and entry.names or {}) do
      names[name] = names[name] or entry
    end
  end
  loaded, by_name = seen, names
end

local function find(name)
  name = name:lower()
  return by_name[name] or by_name["*" .. (name:match("%..+$") or "")]
end

--- Runs during the handshake. Without a match, the default certificate is sent.
function _M.choose()
  local name = ssl.server_name()
  local entry = name and find(name)
  if not entry then
    return
  end
  local ok, err = ssl.clear_certs()
  if ok then
    ok, err = ssl.set_cert(entry.chain)
  end
  if ok then
    ok, err = ssl.set_priv_key(entry.key)
  end
  if not ok then
    ngx.log(ngx.ERR, "certificate not set: ", err)
    return ngx.exit(ngx.ERROR)
  end
end

--- Reads the certificates in the master process.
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
