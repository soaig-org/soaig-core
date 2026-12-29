--- Turns the schemas of an OpenAPI document into functions that check a value, once, when
-- the configuration is loaded.
--
-- A check receives a value and the state of the request, and returns nil or a problem:
--   place    where, in the names of the document: ".items[0].quantity"
--   message  what is wrong
--   name     field that the client invented
-- The logs hold the first two, which never repeat what the client sent.
local formats = require "plugins.request-validator.formats"
local patterns = require "plugins.request-validator.pattern"
local pointer = require "plugins.request-validator.pointer"
local values = require "plugins.request-validator.values"

local _M = {}

local type_of = values.type

-- Checks before the request is refused: a small body can need a huge number of them.
local MAX_STEPS = 1000000
-- Work before the worker serves other requests: 1 for a check, more for an expression.
local TURN = 5000
local EXPRESSION_WORK = 50
-- References followed inside one another: a schema may only refer to itself.
local MAX_REFERENCES = 500

local function problem(message, name)
  return { place = "", message = message, name = name }
end

--- Puts the place of a value before the one of its problem.
local function inside(place, found)
  if found then
    found.place, found.is_type = place .. found.place, nil
  end
  return found
end

--- Notes that a value could not be checked. `result` is "too_complex", which ends the checks
-- and refuses the request, or "unchecked" when the plugin does not understand this part of
-- the document: another form may still suit the value.
local function halt(run, result, message)
  if not run.halted or result == "too_complex" then
    run.halted, run.reason = result, message
  end
  return problem(message)
end

--- A check for what the plugin does not understand. It only matters to the requests that
-- need it.
function _M.unreadable(reason)
  return function(_, run)
    return halt(run, "unchecked", reason)
  end
end

--- Tells whether a text matches an expression. One that cannot be compared ends the checks.
local function is_match(matches, text, run)
  run.work = run.work + EXPRESSION_WORK
  local found = matches(text)
  if found == nil then
    halt(run, "too_complex", "holds a text that cannot be compared with its expression")
  end
  return found
end

local function rule(kind, is_right, message)
  return function(value, run)
    if type_of(value) == kind and not is_right(value, run) then
      return problem(message)
    end
  end
end

local function compile_list(document, list)
  local checks = {}
  for i, item in ipairs(list) do
    checks[i] = _M.compile(document, item)
  end
  return checks
end

local function compile_map(document, map)
  local checks = {}
  for name, item in pairs(map) do
    checks[name] = _M.compile(document, item)
  end
  return checks
end

local function characters(text)
  local _, count = text:gsub("[^\128-\191]", "")
  return count
end

local function size(object)
  local count = 0
  for _ in pairs(object) do
    count = count + 1
  end
  return count
end

-- keywords ------------------------------------------------------------------

-- By name: the type of their value in Lua, then a function that receives this value, the
-- schema and the document, and returns a check.
local KEYWORDS = {}

local function matches_type(name, value)
  local kind = type_of(value)
  return kind == name or name == "integer" and kind == "number" and value % 1 == 0
end

local function check_type(names)
  local message = "must be of type " .. table.concat(names, " or ")
  return function(value)
    for _, name in ipairs(names) do
      if matches_type(name, value) then
        return nil
      end
    end
    return { place = "", message = message, is_type = true }
  end
end

local function check_values(allowed, message)
  local known = {}
  for _, value in ipairs(allowed) do
    known[values.canonical(value)] = true
  end
  return function(value)
    if not known[values.canonical(value)] then
      return problem(message)
    end
  end
end

KEYWORDS.enum = { "table", function(allowed)
  return check_values(allowed, "is not one of the values of the document")
end }

-- OpenAPI 3.0 writes a limit, then says that it is excluded.
KEYWORDS.minimum = { "number", function(limit, schema)
  if schema.exclusiveMinimum == true then
    return rule("number", function(value) return value > limit end, "must be more than " .. limit)
  end
  return rule("number", function(value) return value >= limit end, "must be at least " .. limit)
end }

KEYWORDS.maximum = { "number", function(limit, schema)
  if schema.exclusiveMaximum == true then
    return rule("number", function(value) return value < limit end, "must be less than " .. limit)
  end
  return rule("number", function(value) return value <= limit end, "must be at most " .. limit)
end }

KEYWORDS.exclusiveMinimum = { "number", function(limit)
  return rule("number", function(value) return value > limit end, "must be more than " .. limit)
end }

KEYWORDS.exclusiveMaximum = { "number", function(limit)
  return rule("number", function(value) return value < limit end, "must be less than " .. limit)
end }

KEYWORDS.multipleOf = { "number", function(divisor)
  return rule("number", function(value)
    -- 0.3 is not exactly three times 0.1 for a computer.
    local times = value / divisor
    return math.abs(times - math.floor(times + 0.5)) <= 4e-16 * math.abs(times)
  end, "must be a multiple of " .. divisor)
end }

KEYWORDS.minLength = { "number", function(limit)
  return rule("string", function(text) return characters(text) >= limit end, "must have at least " .. limit .. " characters")
end }

KEYWORDS.maxLength = { "number", function(limit)
  return rule("string", function(text) return characters(text) <= limit end, "must have at most " .. limit .. " characters")
end }

KEYWORDS.pattern = { "string", function(source)
  local matches = patterns.compile(source)
  if not matches then
    return _M.unreadable("the expression " .. source .. " is not valid")
  end
  return rule("string", function(text, run) return is_match(matches, text, run) end, "must match " .. source)
end }

KEYWORDS.format = { "string", function(name)
  for kind, known in pairs(formats) do
    if known[name] then
      return rule(kind, known[name], "must have the format " .. name)
    end
  end
end }

KEYWORDS.minItems = { "number", function(limit)
  return rule("array", function(list) return #list >= limit end, "must have at least " .. limit .. " items")
end }

KEYWORDS.maxItems = { "number", function(limit)
  return rule("array", function(list) return #list <= limit end, "must have at most " .. limit .. " items")
end }

KEYWORDS.uniqueItems = { "boolean", function(wanted)
  return wanted and rule("array", function(list)
    local seen = {}
    for _, item in ipairs(list) do
      local text = values.canonical(item)
      if seen[text] then
        return false
      end
      seen[text] = true
    end
    return true
  end, "must not have the same item twice")
end }

--- Checks the items of a list, with one check for each of the first ones, then another for
-- the rest.
local function check_items(first, rest)
  return function(value, run)
    if type_of(value) ~= "array" then
      return nil
    end
    for i, item in ipairs(value) do
      local check = first[i] or rest
      local found = check and check(item, run)
      if found then
        return inside("[" .. i - 1 .. "]", found)
      end
    end
  end
end

--- `items` is true or false in a schema that lists the first ones, so it has no type here.
KEYWORDS.items = { nil, function(items, schema, document)
  return check_items(compile_list(document, schema.prefixItems or {}), _M.compile(document, items))
end }

KEYWORDS.prefixItems = { "table", function(list, schema, document)
  return schema.items == nil and check_items(compile_list(document, list)) or nil
end }

KEYWORDS.contains = { nil, function(source, schema, document)
  local check, least, most = _M.compile(document, source), schema.minContains or 1, schema.maxContains or math.huge
  return function(value, run)
    if type_of(value) ~= "array" then
      return nil
    end
    local count = 0
    for _, item in ipairs(value) do
      count = count + (check(item, run) and 0 or 1)
    end
    if count < least or count > most or run.halted then
      return problem("does not hold the right number of the expected items")
    end
  end
end }

KEYWORDS.minProperties = { "number", function(limit)
  return rule("object", function(object) return size(object) >= limit end, "must have at least " .. limit .. " fields")
end }

KEYWORDS.maxProperties = { "number", function(limit)
  return rule("object", function(object) return size(object) <= limit end, "must have at most " .. limit .. " fields")
end }

local function check_required(names)
  return function(value)
    if type_of(value) ~= "object" then
      return nil
    end
    for _, name in ipairs(names) do
      if value[name] == nil then
        return { place = "." .. name, message = "is required" }
      end
    end
  end
end

--- A field that only the API writes is only required in its answers.
KEYWORDS.required = { "table", function(names, schema, document)
  local wanted, properties = {}, schema.properties or {}
  for _, name in ipairs(names) do
    if pointer.resolve(document, properties[name]).readOnly ~= true then
      wanted[#wanted + 1] = name
    end
  end
  return check_required(wanted)
end }

--- Checks the fields that match an expression. Returns whether there was one, and a problem.
local function check_patterns(by_pattern, name, item, run)
  local known = false
  for _, entry in ipairs(by_pattern) do
    if is_match(entry.matches, name, run) then
      known = true
      local found = entry.check(item, run)
      if found then
        return true, inside(".*", found)
      end
    end
  end
  return known
end

local function check_field(fields, name, item, run)
  local check = fields.by_name[name]
  local found = check and check(item, run)
  if found then
    return inside("." .. name, found)
  end
  local matched
  matched, found = check_patterns(fields.by_pattern, name, item, run)
  if found or check or matched or fields.others == nil then
    return found
  end
  if fields.others == false then
    return problem("has an unknown field", name)
  end
  return inside(".*", fields.others(item, run))
end

local function compile_patterns(document, map)
  local entries = {}
  for source, schema in pairs(map) do
    local matches, check = patterns.compile(source), _M.compile(document, schema)
    if not matches then
      -- Any field may be concerned.
      matches, check = function() return true end, _M.unreadable("the expression " .. source .. " is not valid")
    end
    entries[#entries + 1] = { matches = matches, check = check }
  end
  return entries
end

local function check_fields(schema, document)
  local others = schema.additionalProperties
  local fields = {
    by_name = compile_map(document, schema.properties or {}),
    by_pattern = compile_patterns(document, schema.patternProperties or {}),
    others = others,
  }
  if type(others) == "table" then
    fields.others = _M.compile(document, others)
  elseif others == true then
    fields.others = nil
  end
  return function(value, run)
    if type_of(value) ~= "object" then
      return nil
    end
    for name, item in pairs(value) do
      local found = check_field(fields, name, item, run)
      if found then
        return found
      end
    end
  end
end

KEYWORDS.propertyNames = { "table", function(source, _, document)
  local check = _M.compile(document, source)
  return function(value, run)
    for name in pairs(type_of(value) == "object" and value or {}) do
      if check(name, run) then
        return problem("has a field whose name is not allowed", name)
      end
    end
  end
end }

--- Applies a check when a field is there.
local function check_dependents(checks)
  return function(value, run)
    for name, check in pairs(type_of(value) == "object" and checks or {}) do
      local found = value[name] ~= nil and check(value, run)
      if found then
        return found
      end
    end
  end
end

KEYWORDS.dependentRequired = { "table", function(map)
  local checks = {}
  for name, names in pairs(map) do
    checks[name] = check_required(names)
  end
  return check_dependents(checks)
end }

KEYWORDS.dependentSchemas = { "table", function(map, _, document)
  return check_dependents(compile_map(document, map))
end }

KEYWORDS.allOf = { "table", function(list, _, document)
  local checks = compile_list(document, list)
  return function(value, run)
    for _, check in ipairs(checks) do
      local found = check(value, run)
      if found then
        return found
      end
    end
  end
end }

--- Tries several forms. Returns how many suit the value, and a problem when none does:
-- the one of the only form that has the right type, such as an object that may be null.
local function try_all(checks, value, run)
  local count, useful, problems = 0, nil, 0
  for _, check in ipairs(checks) do
    local found = check(value, run)
    if not found then
      count = count + 1
    elseif not found.is_type then
      useful, problems = found, problems + 1
    end
  end
  return count, problems == 1 and useful or problem("does not match any of the forms of the document")
end

KEYWORDS.anyOf = { "table", function(list, _, document)
  local checks = compile_list(document, list)
  return function(value, run)
    local count, found = try_all(checks, value, run)
    return count == 0 and found or nil
  end
end }

KEYWORDS.oneOf = { "table", function(list, _, document)
  local checks = compile_list(document, list)
  return function(value, run)
    local count, found = try_all(checks, value, run)
    if count > 1 or run.halted then
      return problem("matches several forms of the document")
    end
    return count == 0 and found or nil
  end
end }

KEYWORDS["not"] = { "table", function(source, _, document)
  local check = _M.compile(document, source)
  return function(value, run)
    if not check(value, run) or run.halted then
      return problem("has a form that the document excludes")
    end
  end
end }

KEYWORDS["if"] = { "table", function(source, schema, document)
  local condition = _M.compile(document, source)
  local when_true = _M.compile(document, schema["then"])
  local when_false = _M.compile(document, schema["else"])
  return function(value, run)
    local failed = condition(value, run)
    if run.halted then
      return problem(run.reason)
    end
    return (failed and when_false or when_true)(value, run)
  end
end }

for _, keyword in ipairs({ "unevaluatedProperties", "unevaluatedItems", "$dynamicRef", "$recursiveRef" }) do
  KEYWORDS[keyword] = { nil, function(value)
    return value ~= true and _M.unreadable("the keyword " .. keyword .. " is not supported") or nil
  end }
end

-- The cheapest first. The others only run on a value that has the right form.
local ORDER = {
  "$dynamicRef", "$recursiveRef", "enum", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
  "minLength", "maxLength", "format", "pattern", "minItems", "maxItems", "minProperties", "maxProperties", "required",
  "dependentRequired", "propertyNames", "prefixItems", "items", "uniqueItems", "contains", "dependentSchemas", "allOf",
  "anyOf", "oneOf", "not", "if", "unevaluatedProperties", "unevaluatedItems",
}

-- schemas -------------------------------------------------------------------

local function compile_keyword(document, schema, keyword)
  local wanted, build = KEYWORDS[keyword][1], KEYWORDS[keyword][2]
  local value = schema[keyword]
  -- OpenAPI 3.0 excludes a limit with true or false. A field that says "required: true" is a
  -- frequent mistake, which means nothing.
  if value == nil or type(value) == "boolean" and (keyword == "required" or keyword:find("^exclusive")) then
    return nil
  end
  if wanted and type(value) ~= wanted then
    return _M.unreadable("the keyword " .. keyword .. " has a wrong value")
  end
  return build(value, schema, document) or nil
end

--- The schemas that a document shares are compiled once, and may contain themselves.
local shared = setmetatable({}, { __mode = "k" })

local function compile_reference(document, reference)
  shared[document] = shared[document] or {}
  local known = shared[document][reference]
  if not known then
    local target = pointer.find(document, reference)
    if target == nil then
      return _M.unreadable("the reference " .. reference .. " is not in the document")
    end
    known = { check = _M.unreadable("the reference " .. reference .. " cannot be read") }
    shared[document][reference] = known
    known.check = _M.compile(document, target)
  end
  return function(value, run)
    if run.references >= MAX_REFERENCES then
      return halt(run, "too_complex", "is too complex to be checked")
    end
    run.references = run.references + 1
    local found = known.check(value, run)
    run.references = run.references - 1
    return found
  end
end

local function type_check(schema)
  if schema.type ~= nil then
    return check_type(type(schema.type) == "table" and schema.type or { tostring(schema.type) })
  end
end

local function checks_of(document, schema)
  local checks = { type_check(schema) }
  if type(schema["$ref"]) == "string" then
    checks[#checks + 1] = compile_reference(document, schema["$ref"])
  end
  -- No type for const: it may be null, false or a list.
  if schema.const ~= nil then
    checks[#checks + 1] = check_values({ schema.const }, "is not the value of the document")
  end
  for _, keyword in ipairs(ORDER) do
    checks[#checks + 1] = compile_keyword(document, schema, keyword)
  end
  if schema.properties or schema.patternProperties or schema.additionalProperties ~= nil then
    checks[#checks + 1] = check_fields(schema, document)
  end
  return checks
end

--- Counts a check, and lets the worker serve other requests from time to time.
local function advance(run)
  run.steps, run.work = run.steps + 1, run.work + 1
  if run.work >= TURN then
    run.work = 0
    ngx.sleep(0)
  end
  return run.steps <= MAX_STEPS
end

--- Compiles a schema, which may also be true, for anything, false, for nothing, or absent.
function _M.compile(document, schema)
  if schema == false then
    return function() return problem("is not allowed") end
  end
  if type(schema) ~= "table" then
    return function() end
  end
  local checks, is_nullable = checks_of(document, schema), schema.nullable == true
  return function(value, run)
    if run.halted == "too_complex" then
      return problem(run.reason)
    end
    if not advance(run) then
      return halt(run, "too_complex", "is too complex to be checked")
    end
    if is_nullable and type_of(value) == "null" then
      return nil
    end
    for _, check in ipairs(checks) do
      local found = check(value, run)
      if found then
        return found
      end
    end
  end
end

--- State of a request, for the checks.
function _M.start()
  return { steps = 0, work = 0, references = 0 }
end

return _M
