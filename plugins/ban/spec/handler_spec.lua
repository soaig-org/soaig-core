local cjson = require "cjson.safe"
local soaig = require "soaig"

describe("ban", function()
  local plugin, request, now, attack, calls, answers, secret

  before_each(function()
    helpers.reset()
    package.loaded["plugins.ban.abuseipdb"] = nil
    plugin = helpers.fresh("plugins.ban.handler")
    now, attack, calls, secret = 1000200, true, {}, "k3y"
    answers = {
      check = { status = 200, body = '{"data":{"abuseConfidenceScore":80}}' }, report = { status = 200, body = "{}" },
    }
    stub(soaig.http, "request", function(url, options)
      local operation = url:match("^https://api%.abuseipdb%.com/api/v2/(%a+)")
      calls[#calls + 1] = { operation = operation, url = url, options = options }
      local answer = answers[operation]
      return answer.status and { status = answer.status, body = answer.body, headers = answer.headers or {} }, answer.err
    end)
    stub(soaig.secrets, "get", function(name)
      return name == "abuse" and secret or nil
    end)
    stub(soaig.metrics, "inc")
  end)
  after_each(function()
    soaig.http.request:revert()
    soaig.secrets.get:revert()
    soaig.metrics.inc:revert()
    helpers.reset()
  end)

  local function settings(options)
    local conf = {
      attacks = 2, period = 600, duration = 3600, max_duration = 10000, never = { "198.51.100.0/28" },
      private_addresses = false,
    }
    for name, value in pairs(options or {}) do
      conf[name] = value
    end
    conf = assert(plugin.prepare(conf))
    conf._id = "p1"
    return conf
  end

  --- Stands in for the plugin waf.
  local function inspect()
    if attack == "over_limit" then
      soaig.findings.note({ finding = "over_limit", refused = true })
      return soaig.response.error(429, "rate_limited", "")
    end
    local rules = { { id = 942100, message = "SQL", fields = { "ARGS:a" } }, { name = "internal", fields = {} } }
    soaig.findings.record({ _id = "p2" }, attack == "unreadable" and { finding = "unreadable", refused = true }
      or { finding = "attack", refused = attack ~= "detected", rules = rules })
    if attack ~= "detected" then
      soaig.response.error(403, "request_blocked", "")
    end
  end

  --- Sends a request, runs the timer that it may start, and returns the code of the refusal.
  local function send(conf, ip, options)
    options = options or {}
    request = helpers.context({
      var = { remote_addr = ip or "203.0.113.7", request_id = "42" }, path = "/secret",
      now = function() return now end, no_timer = options.no_timer, lifted_bans = options.lifted_bans,
    })
    request.time = function() return math.floor(now) end
    plugin.access(conf)
    if attack and not request.exited then
      inspect()
    end
    plugin.log(conf)
    if request.timer.callback and not options.no_timer then
      request.timer.callback(options.premature or false, unpack(request.timer.arguments))
    end
    return request.exited and cjson.decode(request.body()).error.code
  end

  local function logged()
    return request.logs[#request.logs].message
  end

  it("refuses an address after several attacks, until the end of the ban", function()
    local conf = settings()
    assert.equal("request_blocked", send(conf))
    assert.equal("request_blocked", send(conf))
    assert.equal("ban: 203.0.113.7 is banned from the workspace default for 3600 seconds", logged())
    attack = false
    assert.equal("address_banned", send(conf))
    assert.equal(403, request.exited)
    assert.stub(soaig.metrics.inc).was_called_with("soaig_bans_total", 'workspace="default"')
    assert.stub(soaig.metrics.inc).was_called_with("soaig_banned_requests_total", 'workspace="default"')
    assert.same({ { finding = "banned", refused = true } }, soaig.findings.list())
    assert.is_nil(send(conf, "203.0.113.8"))
    now = now + 3600
    assert.is_nil(send(conf))
    assert.equal(0, #calls)
  end)

  it("bans for longer each time, up to a limit", function()
    local conf = settings()
    for _, duration in ipairs({ 3600, 7200, 10000, 10000 }) do
      send(conf)
      send(conf)
      assert.matches("for " .. duration .. " seconds$", logged())
      now = now + duration
    end
    now = now + 10000
    ngx.shared.soaig_bans:flush_all()
    send(conf)
    send(conf)
    assert.matches("for 3600 seconds$", logged())
  end)

  it("never bans for less than the first duration", function()
    local conf = settings({ max_duration = 60 })
    send(conf)
    send(conf)
    assert.matches("for 3600 seconds$", logged())
  end)

  it("counts the attacks of a period that slides", function()
    local conf = settings({ attacks = 4 })
    now = 1000200 + 540
    for _ = 1, 3 do
      send(conf)
    end
    now = now + 120
    send(conf)
    assert.equal(0, #request.logs)
    send(conf)
    assert.matches("is banned", logged())
  end)

  it("starts again once the ban is lifted", function()
    local conf = settings()
    send(conf)
    send(conf)
    local lifted = { lifted_bans = { ["default|203.0.113.7"] = now } }
    assert.equal("request_blocked", send(conf, nil, lifted))
    assert.equal("request_blocked", send(conf, nil, lifted))
    now = now + 1
    assert.equal("request_blocked", send(conf, nil, lifted))
  end)

  it("bans the network of an IPv6 address", function()
    local conf = settings()
    send(conf, "2001:db8:1:2::1")
    send(conf, "2001:db8:1:2::2")
    assert.equal("address_banned", send(conf, "2001:db8:1:2::3"))
    assert.equal("request_blocked", send(conf, "2001:db8:1:3::1"))
  end)

  it("bans neither a private address nor the ones of the list", function()
    local conf = settings({ attacks = 1 })
    for _, ip in ipairs({ "10.0.0.7", "198.51.100.3", "unix:" }) do
      send(conf, ip)
      assert.equal("request_blocked", send(conf, ip))
    end
    conf = settings({ attacks = 1, private_addresses = true, abuseipdb = { secret = "abuse", score = 80, report = true } })
    send(conf, "10.0.0.7")
    assert.equal("address_banned", send(conf, "10.0.0.7"))
    assert.equal(0, #calls)
  end)

  it("only counts the attacks that were refused", function()
    local conf = settings({ attacks = 1 })
    for _, found in ipairs({ "detected", "unreadable", false }) do
      attack = found
      send(conf)
      assert.is_not.equal("address_banned", send(conf))
    end
  end)

  it("bans an address that passes its limits again and again, when asked to", function()
    attack = "over_limit"
    local conf = settings({ attacks = 1 })
    for _ = 1, 20 do
      assert.equal("rate_limited", send(conf))
    end
    conf = settings({ attacks = 1, refusals = 10 })
    for _ = 1, 10 do
      assert.equal("rate_limited", send(conf))
    end
    assert.equal("address_banned", send(conf))
    local found = require("soaig.bans").report({ lifted_bans = {} })[1]
    assert.same({ 0, 10 }, { found.attacks, found.refusals })
  end)

  it("counts the attacks and the requests over a limit apart", function()
    local conf = settings({ attacks = 2, refusals = 10 })
    send(conf)
    attack = "over_limit"
    for _ = 1, 9 do
      send(conf)
    end
    assert.equal("rate_limited", send(conf))
    assert.equal("address_banned", send(conf))
  end)

  it("counts nothing when memory is full", function()
    local add = stub(soaig.counters, "add", function() return nil, "no memory" end)
    local conf = settings({ attacks = 1 })
    send(conf)
    assert.equal("request_blocked", send(conf))
    add:revert()
  end)

  it("refuses an address that it cannot read in the settings", function()
    assert.same({ nil, "invalid address x" }, { plugin.prepare({ never = { "x" } }) })
  end)

  describe("with AbuseIPDB", function()
    local function confirmed(options)
      local abuseipdb = { secret = "abuse", score = 80, report = true }
      for name, value in pairs(options or {}) do
        abuseipdb[name] = value
      end
      return settings({ abuseipdb = abuseipdb })
    end

    --- Attacks as many times as it takes, from an address that nothing is known of.
    local function attack_twice(conf, options)
      ngx.shared.soaig_bans:flush_all()
      ngx.shared.soaig_counters:flush_all()
      send(conf, nil, options)
      return send(conf, nil, options)
    end

    it("bans when the score confirms it, and reports the attack", function()
      local conf = confirmed()
      send(conf)
      assert.equal(0, #calls)
      assert.equal("request_blocked", send(conf))
      assert.equal("address_banned", send(conf))
      assert.equal(2, #calls)
      assert.equal("https://api.abuseipdb.com/api/v2/check?ipAddress=203.0.113.7", calls[1].url)
      assert.same({ Key = "k3y", Accept = "application/json" }, calls[1].options.headers)
      assert.equal("POST", calls[2].options.method)
      assert.same({
        ip = "203.0.113.7", categories = "21,16",
        comment = "Web application firewall: 2 attacks in 600 seconds. Last one: SQL injection (rule 942100).",
      }, ngx.decode_args(calls[2].options.body))
      assert.equal(80, require("soaig.bans").report({ lifted_bans = {} })[1].abuse_score)
    end)

    it("does not ban an address with a low score, and does not ask at each attack", function()
      answers.check.body = '{"data":{"abuseConfidenceScore":79}}'
      local conf = confirmed()
      attack_twice(conf)
      assert.equal("ban: 203.0.113.7 is not banned, its score on AbuseIPDB is 79", logged())
      assert.equal("report", calls[2].operation)
      assert.equal("request_blocked", send(conf))
      assert.equal(2, #calls)
    end)

    it("asks and reports separately", function()
      attack_twice(confirmed({ report = false }))
      assert.same({ 1, "check" }, { #calls, calls[1].operation })
      local conf = confirmed({ score = 0 })
      attack_twice(conf)
      assert.same({ 2, "report" }, { #calls, calls[2].operation })
      assert.equal("address_banned", send(conf))
    end)

    it("never reports an address that only passes its limits", function()
      attack = "over_limit"
      local function flood(options)
        local conf = settings({ refusals = 10, abuseipdb = options })
        for _ = 1, 10 do
          send(conf)
        end
        return send(conf)
      end
      assert.equal("address_banned", flood({ secret = "abuse", score = 80, report = true }))
      assert.same({ 1, "check" }, { #calls, calls[1].operation })
      ngx.shared.soaig_bans:flush_all()
      assert.equal("address_banned", flood({ secret = "abuse", score = 0, report = true }))
      assert.equal(1, #calls)
    end)

    it("bans nobody without an answer, and leaves AbuseIPDB alone for a while", function()
      for _, answer in ipairs({ { err = "timeout" }, { status = 401 }, { status = 500 } }) do
        answers.check, calls = answer, {}
        local conf = confirmed()
        attack_twice(conf)
        assert.matches("not banned, AbuseIPDB did not confirm it: " .. (answer.err or "status " .. (answer.status or "")), logged())
        assert.equal(1, #calls)
        attack_twice(conf)
        assert.matches("no call before", logged())
        assert.equal(1, #calls)
        now = now + 61
      end
    end)

    it("waits for the end of the day when the quota is used", function()
      answers.check = { status = 429, headers = { ["Retry-After"] = "7000" } }
      attack_twice(confirmed())
      now = now + 6900
      attack_twice(confirmed())
      assert.equal(1, #calls)
      now = now + 101
      attack_twice(confirmed())
      assert.equal(2, #calls)
    end)

    it("does not trust an answer without score", function()
      for _, body in ipairs({ "{", "[]", '{"data":1}', '{"data":{}}', '{"data":{"abuseConfidenceScore":"100"}}' }) do
        answers.check.body = body
        attack_twice(confirmed())
        assert.matches("the answer has no score", logged())
      end
    end)

    it("bans even when the report fails", function()
      answers.report = { status = 422 }
      local conf = confirmed()
      attack_twice(conf)
      assert.equal("ban: 203.0.113.7 is not reported to AbuseIPDB: status 422", logged())
      assert.equal("address_banned", send(conf))
      -- Reported less than 15 minutes ago.
      answers.report = { status = 429 }
      now = now + 4000
      attack_twice(conf)
      assert.matches("is banned", logged())
    end)

    it("needs a key and a timer", function()
      attack_twice(confirmed({ secret = "other" }))
      assert.matches("no secret named other", logged())
      assert.same({ "other" }, plugin.secrets(settings({ abuseipdb = { secret = "other" } })))
      assert.same({}, plugin.secrets(settings()))
      attack_twice(confirmed(), { no_timer = true })
      assert.matches("AbuseIPDB is not asked", logged())
      attack_twice(confirmed(), { premature = true })
      assert.equal(0, #calls)
    end)

    it("describes an attack that only the rules of the administrator found", function()
      local abuseipdb = require "plugins.ban.abuseipdb"
      assert.is_true(abuseipdb.report("k", "203.0.113.7", { count = 1, period = 60, rules = { { name = "internal" } } }))
      assert.same({
        ip = "203.0.113.7", categories = "21", comment = "Web application firewall: 1 attacks in 60 seconds.",
      }, ngx.decode_args(calls[1].options.body))
    end)
  end)
end)
