local plugin = require "plugins.webhook-signature.handler"
local secrets = require "soaig.secrets"
local soaig = require "soaig"

describe("webhook-signature", function()
  local get = secrets.get

  after_each(function()
    secrets.get = get
    helpers.reset()
  end)

  -- Examples of the documentation of GitHub and of Slack. The one of Stripe was signed with its Python library.
  -- The secret of Slack is in two parts, so that no tool takes it for a real one.
  local GITHUB = {
    provider = "github", secret = "It's a Secret to Everybody", body = "Hello, World!",
    headers = { ["X-Hub-Signature-256"] = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17" },
  }
  local SLACK = {
    provider = "slack", secret = "8f742231b10e8888" .. "abcd99yyyzzz85a5", now = 1531420618,
    body = "token=xyzz0WbapA4vBCDEFasx0q6G&team_id=T1DC2JH3J&team_domain=testteamnow&channel_id=G8PSS9T3V"
      .. "&channel_name=foobar&user_id=U2CERLKJA&user_name=roadrunner&command=%2Fwebhook-collect&text="
      .. "&response_url=https%3A%2F%2Fhooks.slack.com%2Fcommands%2FT1DC2JH3J%2F397700885554%2F96rGlfmibIGlgcZRskXaIFfN"
      .. "&trigger_id=398738663015.47445629121.803a0bc887a14d10d2c447fce8b6703c",
    headers = {
      ["X-Slack-Request-Timestamp"] = "1531420618",
      ["X-Slack-Signature"] = "v0=a2114d57b48eac39b9ad189dd8316235a7b4a8d21a10bd27519666489c69b503",
    },
  }
  local STRIPE_V1 = "fa4398c560eebf9dc32280d9afbbbb2f2315b0b0a876c42f185953c44f000d5b"
  local STRIPE = {
    provider = "stripe", secret = "a signing secret", now = 1766923200, body = '{"id":"evt_1"}',
    headers = { ["Stripe-Signature"] = "t=1766923200,v1=" .. STRIPE_V1 },
  }

  --- Sends an example, with some of its fields replaced.
  local function call(example, changes)
    local options = setmetatable(changes or {}, { __index = example })
    secrets.get = function(workspace, name)
      return workspace == "default" and name == "hook" and options.secret or nil
    end
    local body = options.body
    local request = helpers.context({
      method = "POST", headers = options.headers, body = body, now = function() return options.now or 0 end,
      var = { http_content_length = body and tostring(#body) }, max_body_size = options.max_body_size,
    })
    plugin.access(plugin.prepare({ provider = options.provider, secret = "hook", max_age = 300 }))
    return request
  end

  local function stripe(value, changes)
    changes = changes or {}
    changes.headers = { ["Stripe-Signature"] = value }
    return call(STRIPE, changes).exited
  end

  it("accepts what the providers sign", function()
    for _, example in ipairs({ GITHUB, SLACK, STRIPE }) do
      local request = call(example)
      assert.is_nil(request.exited, example.provider)
      assert.is_true(soaig.credentials.accepted())
      assert.equal(example.body, request.req.get_body_data())
    end
  end)

  it("accepts a webhook without body", function()
    -- printf '' | openssl dgst -sha256 -hmac key
    local signature = "5d5d139563c95b5967b9bd9a8c9b233a9dedb45072794cd232dc1b74832607d0"
    assert.is_nil(call({ provider = "github", secret = "key", headers = { ["X-Hub-Signature-256"] = "sha256=" .. signature } }).exited)
  end)

  it("refuses another body or another secret", function()
    for _, example in ipairs({ GITHUB, SLACK, STRIPE }) do
      for _, changes in ipairs({ { body = example.body .. " " }, { secret = "other" } }) do
        local request = call(example, changes)
        assert.equal(401, request.exited, example.provider)
        assert.equal('Webhook realm="soaig"', request.header["WWW-Authenticate"])
        assert.is_false(soaig.credentials.accepted())
      end
    end
  end)

  it("refuses a request without a signature that it knows", function()
    for _, example in ipairs({ GITHUB, SLACK, STRIPE }) do
      assert.equal(401, call(example, { headers = {} }).exited)
    end
    local digest = GITHUB.headers["X-Hub-Signature-256"]
    for _, value in ipairs({ "sha256=", "sha1=" .. digest:sub(8), digest:sub(1, -2), digest .. "0", digest:sub(8) }) do
      assert.equal(401, call(GITHUB, { headers = { ["X-Hub-Signature-256"] = value } }).exited, value)
    end
  end)

  it("refuses a signature that is too old, or in the future", function()
    for _, example in ipairs({ SLACK, STRIPE }) do
      for seconds, status in pairs({ [300] = false, [-300] = false, [301] = 401, [-301] = 401 }) do
        assert.equal(status, call(example, { now = example.now + seconds }).exited or false)
      end
    end
    assert.is_nil(call(GITHUB, { now = 4000000000 }).exited)
  end)

  it("refuses a time that is not one", function()
    for _, time in ipairs({ "", "nan", "-1", "0x6951", "1766923200.5" }) do
      assert.equal(401, stripe("t=" .. time .. ",v1=" .. STRIPE_V1), time)
    end
    assert.equal(401, stripe("v1=" .. STRIPE_V1))
    assert.equal(401, call(SLACK, { headers = { ["X-Slack-Signature"] = SLACK.headers["X-Slack-Signature"] } }).exited)
  end)

  it("reads the other fields of Stripe without trusting them", function()
    local wrong = ("0"):rep(64)
    assert.is_nil(stripe("v0=x, v1=" .. wrong .. ",v1=" .. STRIPE_V1 .. ",secret=whsec_*,t=1766923200"))
    assert.equal(401, stripe("t=1766923200,v0=" .. STRIPE_V1))
    assert.equal(401, stripe("t=1766923201,v1=" .. STRIPE_V1))
  end)

  it("tells when the secret is missing", function()
    local request = call(GITHUB, { secret = false })
    assert.equal(503, request.exited)
    assert.matches("no secret named hook", request.logs[1].message)
    assert.same({ "hook" }, plugin.secrets(plugin.prepare({ provider = "github", secret = "hook" })))
  end)

  it("refuses a body that is too large", function()
    assert.equal(413, call(GITHUB, { max_body_size = 5 }).exited)
  end)

  it("keeps the credential that another plugin accepted", function()
    local request = call(GITHUB)
    request.ctx.soaig.credential = { name = "jwt", proof = "token" }
    plugin.access(plugin.prepare({ provider = "github", secret = "hook" }))
    assert.equal("token", soaig.credentials.proof())
  end)
end)
