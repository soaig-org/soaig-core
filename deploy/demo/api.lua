--- The sample API: a bookshop, with the delays and the failures of a real one, and a
-- false model that speaks like OpenAI.
local cjson = require "cjson.safe"

local _M = {}

local BOOKS = {
  { id = 1, title = "Around the World in Eighty Days", author = "Jules Verne", year = 1872, price = 9.5 },
  { id = 2, title = "Pride and Prejudice", author = "Jane Austen", year = 1813, price = 8.9 },
  { id = 3, title = "The Count of Monte Cristo", author = "Alexandre Dumas", year = 1844, price = 14.0 },
  { id = 4, title = "Frankenstein", author = "Mary Shelley", year = 1818, price = 7.5 },
  { id = 5, title = "The Time Machine", author = "H. G. Wells", year = 1895, price = 6.9 },
  { id = 6, title = "Les Misérables", author = "Victor Hugo", year = 1862, price = 16.5 },
  { id = 7, title = "Moby Dick", author = "Herman Melville", year = 1851, price = 11.0 },
  { id = 8, title = "Dracula", author = "Bram Stoker", year = 1897, price = 8.0 },
}
local REVIEWS = {
  { id = 1, book = 1, stars = 5, text = "I missed my train because of it." },
  { id = 2, book = 4, stars = 4, text = "The monster is not who you think." },
  { id = 3, book = 7, stars = 3, text = "A lot of whale." },
  { id = 4, book = 3, stars = 5, text = "Patience pays." },
}
local FAILED_ORDERS = 0.05

local function reply(status, document)
  ngx.status = status
  ngx.say(cjson.encode(document))
end

--- Milliseconds, with a few slow answers as everywhere.
local function wait(least, most)
  local slow = math.random() < 0.03 and 8 or 1
  ngx.sleep(math.random(least, most) * slow / 1000)
end

--- The items where a text contains what the client searches.
local function matching(items, search)
  local found = setmetatable({}, cjson.array_mt)
  for _, item in ipairs(items) do
    local text = (item.title or item.text) .. " " .. (item.author or "")
    if text:lower():find(search:lower(), 1, true) then
      found[#found + 1] = item
    end
  end
  return found
end

local function collection(items)
  return function(id)
    wait(5, 40)
    if not id then
      local search = ngx.req.get_uri_args().search
      return reply(200, { items = matching(items, type(search) == "string" and search or "") })
    end
    local item = items[tonumber(id)]
    if not item then
      return reply(404, { error = "There is nothing with this number." })
    end
    return reply(200, item)
  end
end

local function orders()
  wait(60, 250)
  if math.random() < FAILED_ORDERS then
    return reply(503, { error = "The stock does not answer." })
  end
  return reply(201, { id = math.random(1000, 9999), state = "accepted" })
end

local function completions()
  wait(200, 900)
  local input, output = math.random(200, 2500), math.random(50, 900)
  return reply(200, {
    id = "chatcmpl-demo", object = "chat.completion", model = "demo-model",
    choices = { { index = 0, finish_reason = "stop", message = { role = "assistant", content = "I suggest Jules Verne." } } },
    usage = { prompt_tokens = input, completion_tokens = output, total_tokens = input + output },
  })
end

local handlers = {
  books = collection(BOOKS),
  reviews = collection(REVIEWS),
  orders = orders,
  v1 = completions,
}

function _M.serve()
  local name, id = ngx.var.uri:match("^/(%w+)/?(%d*)")
  local handle = handlers[name]
  if not handle then
    return reply(404, { error = "There is nothing here." })
  end
  return handle(id ~= "" and id or nil)
end

return _M
