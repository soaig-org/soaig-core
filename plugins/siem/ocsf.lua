--- Describes a refused or suspicious request as an event of OCSF, the class HTTP Activity
-- with the profile Security Control: https://schema.ocsf.io/1.4.0/classes/http_activity
local soaig = require "soaig"

local _M = {}

local CATEGORY, CLASS = 4, 4002
local ACTIVITIES = {
  CONNECT = 1, DELETE = 2, GET = 3, HEAD = 4, OPTIONS = 5, POST = 6, PUT = 7, TRACE = 8,
}
local OTHER = 99
local LOW, MEDIUM = 2, 3
local DENIED, OBSERVED = 2, 3
local BLOCKED, DETECTED = 2, 15

local METADATA = {
  version = "1.4.0",
  profiles = { "security_control" },
  product = { name = "Soaig", vendor_name = "Soaig", version = soaig.version },
}

local function metadata(kind, request_id)
  return {
    version = METADATA.version, profiles = METADATA.profiles, product = METADATA.product,
    uid = request_id, event_code = kind,
  }
end

--- The rule that matched first, as the one that explains the event.
local function main_rule(rules)
  local rule = rules and rules[1]
  return rule and { uid = rule.id and tostring(rule.id), name = rule.name or rule.message }
end

--- Address of the client, with its country when it is known.
local function source(request)
  local country = soaig.request.country()
  return { ip = request.client, location = country and { country = country } }
end

--- How serious the event is, and what the gateway did.
local function outcome(event, kind, refused)
  event.severity_id = kind == "attack" and MEDIUM or LOW
  event.is_alert = kind == "attack"
  event.action_id = refused and DENIED or OBSERVED
  event.disposition_id = refused and BLOCKED or DETECTED
  return event
end

--- Takes the kind of the event, whether the client was refused, what a plugin found, if
-- any, and the summary of the request.
function _M.event(kind, refused, found, request)
  local activity = ACTIVITIES[request.method] or OTHER
  return outcome({
    category_uid = CATEGORY,
    class_uid = CLASS,
    activity_id = activity,
    activity_name = activity == OTHER and request.method or nil,
    type_uid = CLASS * 100 + activity,
    time = math.floor(request.started_at * 1000),
    metadata = metadata(kind, request.request_id),
    src_endpoint = source(request),
    dst_endpoint = { hostname = request.host, svc_name = request.service },
    http_request = {
      uid = request.request_id,
      -- OCSF has a list of methods. The name of the activity tells the others.
      http_method = activity ~= OTHER and request.method or nil,
      url = { hostname = request.host, path = request.path },
    },
    http_response = { code = request.status },
    firewall_rule = main_rule(found.rules),
    -- What Soaig knows, and OCSF has no field for.
    unmapped = {
      workspace = request.workspace, route = request.route, consumer = request.consumer,
      finding = found.finding, score = found.score, rules = found.rules,
    },
  }, kind, refused)
end

return _M
