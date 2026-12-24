--- Totals about money, common to the workers. A full dictionary refuses a new total, and
-- never forgets another one to make room for it.
local _M = {}

-- A month, then a week for a control plane that is away. The control plane remembers
-- its last report longer than that, see controlplane/store/costs.go.
local KEEP = 38 * 86400

--- Adds to a total. Returns its value, or nil and a message.
function _M.add(key, amount)
  local dict = ngx.shared.soaig_costs
  local total = dict:incr(key, amount)
  if total then
    return total
  end
  local added, err = dict:safe_add(key, amount, KEEP)
  if not added and err == "exists" then -- another worker was faster
    return dict:incr(key, amount)
  end
  return added and amount or nil, err
end

return _M
