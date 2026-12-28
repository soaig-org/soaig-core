--- Masks the emails, keys and card numbers of a request before a model receives them.
local documents = require "plugins.secret-mask.document"
local soaig = require "soaig"
local values = require "plugins.secret-mask.values"

-- Before llm-proxy, which keeps the body for the providers that replace the first one.
local _M = { name = "secret-mask", version = "0.1.0", priority = 790 }

local MASKED = "soaig_secret_mask_values_total"
soaig.metrics.define(MASKED, "counter", "Values masked in the requests to a model, by type.")

function _M.prepare(config)
  return { kinds = values.kinds(config.types) }
end

local function is_websocket()
  local upgrade = soaig.request.header("upgrade")
  return type(upgrade) == "string" and upgrade:lower():find("websocket", 1, true) ~= nil
end

function _M.access(conf)
  if is_websocket() then
    return soaig.llm.refuse(400, "bad_request", "The gateway cannot mask what a WebSocket carries.")
  end
  local size = soaig.request.body_size()
  if size == 0 then
    return
  end
  local body = soaig.request.body()
  if not body then
    return soaig.llm.refuse(413, "request_too_large", "The request body is too large.")
  end
  local masked, counts = documents.mask(conf.kinds, body)
  if not masked then
    return soaig.llm.refuse(400, "bad_request", "The body must be a JSON document, not compressed.")
  end
  if masked ~= body then
    soaig.request.set_body(masked)
    soaig.state(_M.name).counts = counts
  end
end

--- Tells how many values were masked, never which ones.
function _M.log()
  local counts = soaig.state(_M.name).counts
  if not counts then
    return
  end
  soaig.request.annotate("masked", counts)
  local route = soaig.route.get()
  for kind, count in pairs(counts) do
    soaig.metrics.inc(MASKED, soaig.metrics.labels({
      { "workspace", route.workspace }, { "route", route.name }, { "type", kind },
    }), count)
  end
end

return _M
