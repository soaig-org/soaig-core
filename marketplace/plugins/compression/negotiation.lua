--- Chooses the encoding of an answer from the header Accept-Encoding, see RFC 9110.
local _M = {}

--- Weight of each encoding that the client names, from 0 to 1.
local function weights_of(header)
  local weights = {}
  for item in header:lower():gmatch("[^,]+") do
    local name, parameters = item:match("^%s*([^%s;]+)(.*)$")
    if name then
      weights[name] = tonumber(parameters:match(";%s*q%s*=%s*([%d.]+)") or 1) or 0
    end
  end
  return weights
end

--- Returns the item of `offered`, a list of { name }, that the client prefers, or the first
-- one among equals. Returns nil when it accepts none, or prefers the answer as it is.
function _M.choose(header, offered)
  if not header then
    return nil
  end
  local weights = weights_of(header)
  local best, best_weight = nil, 0
  for _, encoding in ipairs(offered) do
    local weight = weights[encoding.name] or weights["*"] or 0
    if weight > best_weight then
      best, best_weight = encoding, weight
    end
  end
  return (weights.identity or 0) <= best_weight and best or nil
end

return _M
