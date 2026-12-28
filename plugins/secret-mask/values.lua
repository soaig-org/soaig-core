--- Finds the sensitive values of a text and gives each of them a name.
local _M = {}

-- "s": a private key takes several lines.
local OPTIONS = "jos"

-- Each pattern comes after a text that its values always hold: looking for it first is much
-- faster. A client chooses what is read here, so no pattern may read the same part of it
-- again and again.

-- Formats that only a secret has. A password alone looks like any other word.
local KEYS = {
  -- A private key, whole or cut.
  { "PRIVATE KEY", [[-----BEGIN [A-Z0-9 ]{0,40}?PRIVATE KEY(?: BLOCK)?-----]]
    .. [[(?:(?:(?!-----BEGIN).)*?-----END [A-Z0-9 ]{0,40}?PRIVATE KEY(?: BLOCK)?-----|[A-Za-z0-9+/=\s\\]{40,}+)]] },
  -- The name and the password of a URL, unless it is a template such as ${PASSWORD}.
  { "://", [[(?<=://)[^\s/:@"'<>]{0,200}:(?![$<{*%\[])[^\s/?@"'<>]{1,200}(?=@)]] },
  -- JSON Web Tokens.
  { "eyJ", [[(?<![A-Za-z0-9_-])eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{20,}]] },
  -- OpenAI, Anthropic and those who copy them. The digit leaves out names of CSS classes.
  { "sk-", [[\bsk-(?=[A-Za-z_-]{0,80}[0-9])[A-Za-z0-9_-]{20,}]] },
  -- AWS.
  { "AKIA", [[\bAKIA[A-Z2-7]{16}\b]] },
  { "ASIA", [[\bASIA[A-Z2-7]{16}\b]] },
  -- GitHub and GitLab.
  { "gh", [[\bgh[pousr]_[A-Za-z0-9_-]{30,}(?:\.[A-Za-z0-9_-]+)*]] },
  { "github_pat_", [[\bgithub_pat_[A-Za-z0-9_]{30,}]] },
  { "glpat-", [[\bglpat-[A-Za-z0-9_-]{20,}(?:\.[A-Za-z0-9_-]+)*]] },
  -- Google.
  { "AIza", [[\bAIza[A-Za-z0-9_-]{35}]] },
  { "GOCSPX-", [[\bGOCSPX-[A-Za-z0-9_-]{28}]] },
  -- Slack.
  { "xox", [[\bxox[a-z]-[A-Za-z0-9-]{10,}]] },
  { "xapp-", [[\bxapp-[A-Za-z0-9-]{10,}]] },
  -- Stripe.
  { "k_live_", [[\b[sr]k_live_[A-Za-z0-9]{16,}]] },
  { "k_test_", [[\b[sr]k_test_[A-Za-z0-9]{16,}]] },
  { "whsec_", [[\bwhsec_[A-Za-z0-9+/=]{24,}]] },
  -- npm, PyPI and Hugging Face.
  { "npm_", [[\bnpm_[A-Za-z0-9]{36}]] },
  { "pypi-", [[\bpypi-[A-Za-z0-9_-]{50,}]] },
  { "hf_", [[\bhf_[A-Za-z0-9]{30,}]] },
}

-- Letters with accents take two bytes. "git@github.com" is the address of no one.
local EMAIL = { "@", [[(?<![A-Za-z0-9._%+-])(?<![\xC3-\xC9][\x80-\xBF])(?!git@)(?:[A-Za-z0-9._%+-]|[\xC3-\xC9][\x80-\xBF])++]]
  .. [[@(?:(?:[A-Za-z0-9-]|[\xC3-\xC9][\x80-\xBF])++\.){1,20}[A-Za-z]{2,}]] }

-- Numbers of cards start with 2 to 6. A digit, a decimal point or the end of a hash
-- around them tells another number.
local BEFORE, AFTER = [[(?<![0-9a-f])(?<![0-9]\.)]], [[(?![0-9A-Za-z])]]
local LONG = [[(?:2[2-7]|[3-6][0-9])]]
-- What people put between the groups, the no-break spaces of French texts included.
local SPACE = [[( |-|\.|\xC2\xA0|\xE2\x80\xAF)]]
local CARDS = {
  "(?:" .. LONG .. [[[0-9]{14,17}|3[47][0-9]{13}|3[0689][0-9]{12})]],
  LONG .. "[0-9]{2}" .. SPACE .. [[[0-9]{4}\1[0-9]{4}\1[0-9]{4}\1[0-9]{3}]],
  LONG .. "[0-9]{2}" .. SPACE .. [[[0-9]{4}\1[0-9]{4}\1[0-9]{4}]],
  "3[47][0-9]{2}" .. SPACE .. [[[0-9]{6}\1[0-9]{5}]],
  "3[0689][0-9]{2}" .. SPACE .. [[[0-9]{6}\1[0-9]{4}]],
}
for i, card in ipairs(CARDS) do
  CARDS[i] = { "", BEFORE .. card .. AFTER }
end

-- Two groups of digits, which most numbers do not have. In the syntax of Lua.
local GROUPS = "%d%d%d%d[ .%-\194\160\226\128\175]*%d%d%d%d"

local function digits_of(text)
  return (text:gsub("%D", ""))
end

--- Checks the last digit of the number of a card, with the algorithm of Luhn.
local function is_card(text)
  local digits, sum = digits_of(text), 0
  for i = 1, #digits do
    local digit = digits:byte(-i) - 48
    if i % 2 == 0 then
      digit = digit * 2
      digit = digit > 9 and digit - 9 or digit
    end
    sum = sum + digit
  end
  return sum % 10 == 0
end

-- In this order: the password of a URL and its host look like an email address.
--   hint     what a text must hold before its patterns are looked for, if anything
--   accepts  has the last word on what a pattern found
--   same     two values with the same result are one
local KINDS = {
  { name = "key", patterns = KEYS, same = tostring },
  { name = "card", patterns = CARDS, hint = GROUPS, accepts = is_card, same = digits_of },
  { name = "email", patterns = { EMAIL }, same = string.lower },
}

--- Keeps the kinds that `types` names.
function _M.kinds(types)
  local wanted, kinds = {}, {}
  for _, name in ipairs(types) do
    wanted[name] = true
  end
  for _, kind in ipairs(KINDS) do
    if wanted[kind.name] then
      kinds[#kinds + 1] = kind
    end
  end
  return kinds
end

--- Starts to name the values of a request. `counts` tells how many there are by kind.
function _M.start(kinds)
  return { kinds = kinds, names = {}, counts = {} }
end

--- Name of a value, the same one each time it comes back: the model can then tell two
-- people apart, and a conversation that goes on keeps its beginning.
local function name_of(found, kind, value)
  local key = kind.name .. ":" .. kind.same(value)
  if not found.names[key] then
    found.counts[kind.name] = (found.counts[kind.name] or 0) + 1
    found.names[key] = "[" .. kind.name:upper() .. "_" .. found.counts[kind.name] .. "]"
  end
  return found.names[key]
end

--- Text with the names in place of the values.
function _M.mask(found, text)
  for _, kind in ipairs(found.kinds) do
    if not kind.hint or text:find(kind.hint) then
      local function replace(match)
        local value = match[0]
        return (not kind.accepts or kind.accepts(value)) and name_of(found, kind, value) or value
      end
      for _, pattern in ipairs(kind.patterns) do
        if text:find(pattern[1], 1, true) then
          -- An error ends the request: what was not read must not leave.
          text = assert(ngx.re.gsub(text, pattern[2], replace, OPTIONS))
        end
      end
    end
  end
  return text
end

return _M
