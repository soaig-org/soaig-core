--- Refuses for a while the clients that attack, or pass their limits, again and again. Other
-- plugins refuse these requests: this one reads their findings once the request is over.
local abuseipdb = require "plugins.ban.abuseipdb"
local soaig = require "soaig"

-- Before the authentication: a banned client costs nothing more.
local _M = { name = "ban", version = "0.1.0", priority = 1950 }

local BANS = "soaig_bans_total"
local REFUSED = "soaig_banned_requests_total"
-- AbuseIPDB answers in the background. Until then, the attacks of this client do not ask
-- again. Neither do they for an hour after an answer: a free account asks 1000 times a day.
local ANSWER_SECONDS = 60
local REVIEW_SECONDS = 3600

soaig.metrics.define(BANS, "counter", "Addresses banned.")
soaig.metrics.define(REFUSED, "counter", "Requests refused because their address is banned.")

function _M.prepare(config)
  local never, err = soaig.addresses.ranges(config.never)
  if not never then
    return nil, err
  end
  soaig.bans.use()
  return {
    attacks = config.attacks,
    refusals = config.refusals,
    period = config.period,
    duration = config.duration,
    max_duration = math.max(config.duration, config.max_duration),
    never = never,
    private_addresses = config.private_addresses,
    abuseipdb = config.abuseipdb,
  }
end

--- Names of the secrets that the gateway needs, to tell when one is missing.
function _M.secrets(conf)
  return { conf.abuseipdb and conf.abuseipdb.secret }
end

--- The client of this request, or nil when it must never be banned. A private address is
-- often the one of a load balancer, which speaks for everybody.
local function client_of(conf)
  local ip = soaig.request.ip()
  local address = soaig.addresses.parse(ip)
  if not address or soaig.addresses.within(conf.never, address) then
    return nil
  end
  local public = soaig.addresses.is_public(address)
  if not public and not conf.private_addresses then
    return nil
  end
  local client = soaig.bans.find(address)
  client.ip, client.public = ip, public
  return client
end

--- Counts a request of this kind, and returns how many the client made in the period that
-- slides.
local function count(conf, client, kind)
  local period = conf.period
  local now = ngx.now()
  local index = math.floor(now / period)
  -- After a ban, or once it is lifted, the count starts again.
  local key = table.concat({ kind, client.workspace, client.address, client.since, period, "" }, ":")
  local previous = soaig.counters.get(key .. (index - 1))
  local current = soaig.counters.add(key .. index, 1, period * 2, true) or 0
  return math.floor(previous * (1 - (now / period - index)) + current)
end

local function labels_of(workspace)
  return soaig.metrics.labels({ { "workspace", workspace } })
end

local function ban(conf, client, offense, score)
  -- Twice as long as the last time.
  local duration = math.min(conf.duration * 2 ^ client.bans, conf.max_duration)
  local added = soaig.bans.add(client, {
    duration = duration, memory = conf.max_duration, route = offense.route, attacks = offense.rules and offense.count or 0,
    refusals = not offense.rules and offense.count or nil, abuse_score = score,
  })
  if added then
    soaig.metrics.inc(BANS, labels_of(client.workspace))
    soaig.log.warn("ban: ", client.address, " is banned from the workspace ", client.workspace, " for ", duration, " seconds")
  end
end

--- Asks AbuseIPDB about the client, bans it when the answer confirms it, and reports it.
-- Passing a limit is no attack for sure: it is not reported.
-- Runs in a timer: no request waits for it.
local function review(premature, conf, client, offense, secret)
  if premature then
    return
  end
  local options = conf.abuseipdb
  if options.score > 0 then
    local score, err = abuseipdb.score(secret, client.ip)
    if not score then
      soaig.log.error("ban: ", client.address, " is not banned, AbuseIPDB did not confirm it: ", err)
      return
    end
    if score >= options.score then
      ban(conf, client, offense, score)
    else
      soaig.log.warn("ban: ", client.address, " is not banned, its score on AbuseIPDB is ", score)
    end
  end
  soaig.bans.hold(client, REVIEW_SECONDS)
  if options.report and offense.rules then
    local ok, err = abuseipdb.report(secret, client.ip, offense)
    if not ok then
      soaig.log.error("ban: ", client.address, " is not reported to AbuseIPDB: ", err)
    end
  end
end

local function start_review(conf, client, offense)
  if conf.abuseipdb.score == 0 and not offense.rules then
    -- Neither a question nor a report.
    return
  end
  if not soaig.bans.claim(client, ANSWER_SECONDS) then
    return
  end
  local name = conf.abuseipdb.secret
  local secret = soaig.secrets.get(name)
  if not secret then
    soaig.log.error("ban: no secret named ", name, " in SOAIG_SECRETS_DIR for this workspace, AbuseIPDB is not asked")
    return
  end
  local ok, err = ngx.timer.at(0, review, conf, client, offense, secret)
  if not ok then
    soaig.log.error("ban: AbuseIPDB is not asked: ", err)
  end
end

--- What the client did wrong when a plugin refused its request, or nil:
--   kind   name of its counter
--   limit  how many lead to a ban
--   rules  the rules that matched, for an attack only
-- A plugin that only detects may be wrong: nobody is banned for it.
local function offense_of(conf)
  for _, found in ipairs(soaig.findings.list()) do
    if found.refused and found.finding == "attack" then
      return { kind = "attacks", limit = conf.attacks, rules = found.rules or {} }
    end
    if found.refused and found.finding == "over_limit" and conf.refusals then
      return { kind = "refusals", limit = conf.refusals }
    end
  end
end

function _M.access(conf)
  local client = client_of(conf)
  if client and client.ban then
    soaig.metrics.inc(REFUSED, labels_of(client.workspace))
    soaig.findings.record(conf, { finding = "banned", refused = true })
    return soaig.response.error(403, "address_banned", "This address is refused for a while, after too many refused requests.")
  end
end

--- Counts the offense of this request, if any, and bans the client when it made too many.
function _M.log(conf)
  local offense = offense_of(conf)
  local client = offense and client_of(conf)
  if not client then
    return
  end
  offense.count = count(conf, client, offense.kind)
  if offense.count < offense.limit then
    return
  end
  offense.route, offense.period = soaig.route.get().name, conf.period
  -- AbuseIPDB knows nothing of the private addresses.
  local options = client.public and conf.abuseipdb or nil
  if not options or options.score == 0 then
    ban(conf, client, offense)
  end
  if options then
    start_review(conf, client, offense)
  end
end

return _M
