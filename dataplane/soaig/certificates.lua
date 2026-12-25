--- Certificates by host name. Changes are picked up without a restart. They come from:
--
-- - a folder of the gateway, where each subfolder holds tls.crt and tls.key, as Kubernetes
--   mounts them. The names come from the certificate itself;
-- - the control plane, for the hosts of the workspaces. soaig-agent writes them in a file,
--   the one that lasts the longest first.
--
-- For a host that has both, the folder of the gateway wins.
local cjson = require "cjson.safe"
local file = require "soaig.file"
local ssl = require "ngx.ssl"
local pkey = require "resty.openssl.pkey"
local x509 = require "resty.openssl.x509"

local _M = {}

local SCAN_SECONDS = 10

-- By folder: { source, chain, key, names }.
local loaded = {}
-- By host name, with wildcards written "*.example.com".
local by_name = {}
-- The same for the ones of the control plane.
local received_by_name = {}
-- Thumbprint of the account that asks for the certificate of a host. Nil when there is none.
local challenges
-- Content of the file that they come from.
local received
-- The certificate of the hosts that have no other. nginx reads it when it starts.
local default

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
    return nil, "the private key does not match the certificate"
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
  return { chain = chain, key = private, names = names_of(certificate), expires_at = certificate:get_not_after() }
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
  for _, path in ipairs(file.glob(root .. "/*/tls.crt")) do
    local folder = path:match("^(.*)/tls%.crt$")
    local entry = load_folder(folder, loaded[folder])
    seen[folder] = entry
    for _, name in ipairs(entry and entry.names or {}) do
      names[name] = names[name] or entry
    end
  end
  loaded, by_name = seen, names
end

--- Certificates of a list by host: the first one that works, or else the previous one.
local function index(list)
  local names = {}
  for _, item in ipairs(list) do
    local entry, err = parse(item.chain, item.key)
    if not entry then
      ngx.log(ngx.ERR, "certificate for ", table.concat(item.hosts, ", "), " refused: ", err)
    end
    for _, host in ipairs(item.hosts) do
      names[host] = names[host] or entry
    end
  end
  for _, item in ipairs(list) do
    for _, host in ipairs(item.hosts) do
      names[host] = names[host] or received_by_name[host]
    end
  end
  return names
end

--- Reads again the certificates of the control plane. A host whose certificate is broken
-- keeps its previous one.
function _M.receive(path)
  local content = file.read(path)
  if not content or content == received then
    return -- no file before the first message of the control plane
  end
  local document, err = cjson.decode(content)
  if not document then
    ngx.log(ngx.ERR, "certificates of the control plane not read: ", err)
    return
  end
  received, received_by_name, challenges = content, index(document.certificates), document.challenges
  ngx.log(ngx.NOTICE, #document.certificates, " certificates received from the control plane")
end

--- What an authority must read at this path, before it signs a certificate for the host
-- (HTTP-01, RFC 8555). Nil for any other request.
function _M.proof(host, path)
  local thumbprint = challenges and challenges[host]
  local token = thumbprint and path:match("^/%.well%-known/acme%-challenge/([%w_-]+)$")
  return token and token .. "." .. thumbprint
end

local function find(certificates, name)
  return certificates[name] or certificates["*" .. (name:match("%..+$") or "")]
end

--- Runs during the handshake. Without a match, the default certificate is sent.
function _M.choose()
  local name = ssl.server_name()
  if not name then
    return
  end
  name = name:lower()
  local entry = find(by_name, name) or find(received_by_name, name)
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

local function read(root, path)
  if root then
    _M.scan(root)
  end
  if path then
    _M.receive(path)
  end
end

--- When the certificates that come from files expire, for the agent. The control plane
-- knows its own ones.
function _M.report()
  local report = { default }
  for _, entry in pairs(loaded) do
    report[#report + 1] = { host = entry.names[1], expires_at = entry.expires_at }
  end
  return setmetatable(report, cjson.array_mt)
end

--- Reads the certificates in the master process. Every source is optional.
function _M.init(root, path, default_file)
  read(root, path)
  local certificate = default_file and x509.new(file.read(default_file) or "")
  default = certificate and { host = names_of(certificate)[1] or "default", expires_at = certificate:get_not_after() }
end

function _M.init_worker(root, path)
  if root or path then
    assert(ngx.timer.every(SCAN_SECONDS, function(premature)
      if not premature then
        read(root, path)
      end
    end))
  end
end

return _M
