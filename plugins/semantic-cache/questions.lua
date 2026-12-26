--- Questions whose answer is kept, with their vectors, in the memory of the gateway. They
-- are compared one by one: under a thousand, an index would cost more than it saves.
local ffi = require "ffi"
local soaig = require "soaig"

local _M = {}

-- For one agent and one client. Past it, a new question takes the place of another.
local MAX_QUESTIONS = 1000
-- The worker serves other requests between two groups.
local GROUP = 250
local DIGEST_BYTES = 64

local bytes_of = ffi.typeof("const int8_t *")

--- Product of two vectors, and the square of the length of the first.
local function multiply(a, b, size)
  local product, square = 0, 0
  for i = 0, size - 1 do
    product = product + a[i] * b[i]
    square = square + a[i] * a[i]
  end
  return product, square
end

--- Words that hold a digit, and addresses, in order: two questions whose numbers differ
-- never have the same answer, however close they are.
local function identifiers(question)
  local found = {}
  for word in question:lower():gmatch("[%w_@.:/%-]+") do
    word = word:gsub("[.:/%-]+$", "")
    if word:find("[%d@]") or word:find("://", 1, true) then
      found[#found + 1] = word
    end
  end
  return table.concat(found, " ")
end

local function size_of(key)
  return tonumber(soaig.cache.get(key .. ":size")) or 0
end

--- Adds a question, given with its digest and its vector.
function _M.add(key, question, ttl)
  local size = size_of(key)
  local place = size < MAX_QUESTIONS and size + 1 or math.random(MAX_QUESTIONS)
  soaig.cache.set(key .. ":" .. place, question.digest .. question.vector .. question.text, ttl)
  -- Two requests may take the same place: one question is then forgotten.
  soaig.cache.set(key .. ":size", tostring(math.max(size, place)), ttl)
end

--- The closest question whose numbers are the same, at `similarity` or more, as
-- { digest, text, similarity }, or nil. For the access phase: it lets others work.
function _M.nearest(key, question, similarity)
  local dimensions = #question.vector
  local wanted = ffi.cast(bytes_of, question.vector)
  local _, square = multiply(wanted, wanted, dimensions)
  local numbers = identifiers(question.text)
  local best
  for place = 1, size_of(key) do
    local entry = soaig.cache.get(key .. ":" .. place)
    if entry and #entry > DIGEST_BYTES + dimensions then
      local product, other = multiply(ffi.cast(bytes_of, entry) + DIGEST_BYTES, wanted, dimensions)
      local closeness = product / math.sqrt(square * other)
      if closeness >= (best and best.similarity or similarity) then
        local text = entry:sub(DIGEST_BYTES + dimensions + 1)
        if identifiers(text) == numbers then
          best = { digest = entry:sub(1, DIGEST_BYTES), text = text, similarity = closeness }
        end
      end
    end
    if place % GROUP == 0 then
      ngx.sleep(0)
    end
  end
  return best
end

return _M
