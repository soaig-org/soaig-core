local values = require "plugins.secret-mask.values"

describe("values of secret-mask", function()
  local ALL = { "email", "key", "card" }

  local function mask(text, types)
    return values.mask(values.start(values.kinds(types or ALL)), text)
  end

  local function letters(count)
    return ("aB3dE5gH7jK9"):rep(10):sub(1, count)
  end

  -- Written in two parts, so that no tool takes them for real keys.
  local BEGIN = "-----" .. "BEGIN "

  local function private_key(kind)
    return BEGIN .. kind .. "-----\n" .. letters(64) .. "\n-----END " .. kind .. "-----"
  end

  it("masks email addresses", function()
    for text, expected in pairs({
      ["bob@example.com"] = "[EMAIL_1]",
      ["Write to bob.o'neil+a@mail.example.co.uk."] = "Write to bob.o'[EMAIL_1].",
      ["Jérôme <jérôme@example.fr>, bye"] = "Jérôme <[EMAIL_1]>, bye",
      ["联系bob@example.com吧"] = "联系[EMAIL_1]吧",
      ["mailto:bob@example.com?subject=x"] = "mailto:[EMAIL_1]?subject=x",
    }) do
      assert.equal(expected, mask(text))
    end
  end)

  it("leaves what only looks like an email address", function()
    for _, text in ipairs({
      "git@github.com:soaig-org/soaig-core.git", "npm install lodash@4.17.21", "@bob", "bob@localhost", "a @ b.com",
    }) do
      assert.equal(text, mask(text))
    end
  end)

  it("masks keys", function()
    for _, key in ipairs({
      "sk-" .. "proj-" .. letters(40),
      "sk-" .. "ant-api03-" .. letters(80),
      "AKIA" .. "IOSFODNN7EXAMPLE",
      "ghp" .. "_" .. letters(36),
      "ghs" .. "_1234567_" .. letters(36) .. "." .. letters(50) .. "." .. letters(43),
      "github" .. "_pat_" .. letters(60),
      "glpat" .. "-" .. letters(20),
      "AIza" .. letters(35),
      "GOCSPX" .. "-" .. letters(28),
      "xoxb" .. "-1234567890-" .. letters(24),
      "xapp" .. "-1-" .. letters(24),
      "sk" .. "_live_" .. letters(24),
      "rk" .. "_test_" .. letters(24),
      "whsec" .. "_" .. letters(32),
      "npm" .. "_" .. letters(36),
      "pypi" .. "-" .. letters(60),
      "hf" .. "_" .. letters(34),
      "eyJ" .. letters(20) .. ".eyJ" .. letters(40) .. "." .. letters(43),
      private_key("PRIVATE KEY"),
      private_key("RSA PRIVATE KEY"),
      private_key("PGP PRIVATE KEY BLOCK"),
    }) do
      assert.equal("key=[KEY_1], ok", mask("key=" .. key .. ", ok"))
    end
  end)

  it("masks a private key that was cut", function()
    assert.equal("[KEY_1]", mask(BEGIN .. "PRIVATE KEY-----\n" .. letters(64) .. "\n" .. letters(10)))
  end)

  it("masks the password of a URL, and keeps its host", function()
    assert.equal("postgres://[KEY_1]@db.example.com/app", mask("postgres://bob:" .. "hunter2@db.example.com/app"))
    assert.equal("redis://[KEY_1]@cache:6379", mask("redis://:" .. "hunter2@cache:6379"))
  end)

  it("leaves what only looks like a key", function()
    for _, text in ipairs({
      "class=\"sk-folding-cube-wrapper-large\"", "risk-" .. letters(30), "sk-short1", "postgres://user:${PASSWORD}@db/app",
      "http://localhost:8080/a@b", BEGIN .. "PRIVATE KEY----- starts a key", BEGIN .. "CERTIFICATE-----",
    }) do
      assert.equal(text, mask(text))
    end
  end)

  it("masks the numbers of cards", function()
    for _, number in ipairs({
      "4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "4111.1111.1111.1111",
      "4111\194\1601111\194\1601111\194\1601111", "4111\226\128\1751111\226\128\1751111\226\128\1751111",
      "5555555555554444", "2223003122003222", "6011111111111117", "3530111333300000",
      "378282246310005", "3782 822463 10005", "30569309025904", "3056 930902 5904",
      "6205500000000000004", "6205 5000 0000 0000 004",
    }) do
      assert.equal("Card: [CARD_1].", mask("Card: " .. number .. "."))
      assert.equal("CB[CARD_1] 123", mask("CB" .. number .. " 123"))
    end
  end)

  it("leaves what only looks like a card", function()
    for _, text in ipairs({
      "4111111111111112", "1766923200000000", "0.4111111111111111", "14111111111111111", "4111 1111-1111 1111",
      "a4111111111111111", "4111111111111111f", "+33 6 12 34 56 78", "4006381333931",
    }) do
      assert.equal(text, mask(text))
    end
  end)

  -- A pattern that goes back over the same text fails here, or takes minutes.
  it("reads long texts that look like values", function()
    for _, part in ipairs({
      "a", "éa", "a@", "a@b.", BEGIN .. "PRIVATE KEY-----", BEGIN .. "A ", "eyJaaaaaaaa-", "eyJaaaaaaaa.", "sk-", "://a:", "4444 ",
    }) do
      local text = part:rep(200000)
      assert.is_true(#mask(text) > 0)
      assert.equal(text .. " [EMAIL_1]", mask(text .. " bob@example.com"))
    end
  end)

  it("gives a value the same name each time", function()
    local found = values.start(values.kinds(ALL))
    assert.equal("[EMAIL_1], [EMAIL_2], [EMAIL_1]", values.mask(found, "a@x.fr, b@x.fr, A@x.fr"))
    assert.equal("[CARD_1] [EMAIL_2]", values.mask(found, "4111111111111111 b@x.fr"))
    assert.equal("[CARD_1]", values.mask(found, "4111 1111 1111 1111"))
    assert.same({ email = 2, card = 1 }, found.counts)
  end)

  it("only masks the types that it is given", function()
    assert.equal("a@x.fr [CARD_1]", mask("a@x.fr 4111111111111111", { "card" }))
  end)
end)
