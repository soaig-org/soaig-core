--- The interface that chat applications open for the answer of a tool, with the
-- MCP Apps extension. It is one page, the same for every tool: the application
-- gives it the answer that the model reads.
local cjson = require "cjson.safe"

local _M = {}

_M.EXTENSION = "io.modelcontextprotocol/ui"
-- Applications keep this address, some until a person approves a new list of
-- tools: it does not change with the version of the page.
_M.URI = "ui://soaig/data"

local MIME_TYPE = "text/html;profile=mcp-app"

local function read_page()
  local path = assert(package.searchpath("plugins.mcp.view", (package.path:gsub("%.lua", ".html"))))
  local file = assert(io.open(path))
  local content = file:read("*a")
  file:close()
  return content
end

--- Entry of the list of the resources.
_M.RESOURCE = { uri = _M.URI, name = "data", description = "Shows data as a table or as fields.", mimeType = MIME_TYPE }

--- The page. It says that it loads nothing, which the application enforces.
_M.CONTENT = {
  uri = _M.URI,
  mimeType = MIME_TYPE,
  text = read_page(),
  _meta = { ui = { csp = { connectDomains = cjson.empty_array, resourceDomains = cjson.empty_array }, prefersBorder = true } },
}

return _M
