--- Providers of an address, and which of them can take a call.
local soaig = require "soaig"

local _M = {}

local function set(...)
  local values = {}
  for _, value in ipairs({ ... }) do
    values[value] = true
  end
  return values
end

-- Providers whose address is in plugin.yaml. `has_key` tells whether they want one,
-- and `silent` that a stream gives its consumption without being asked to.
_M.KNOWN = {
  openai = { has_key = true, serves = set("chat", "responses", "embeddings") },
  anthropic = { has_key = true, serves = set("chat", "messages") },
  mistral = { has_key = true, serves = set("chat", "embeddings"), silent = true },
  gemini = { has_key = true, serves = set("chat", "embeddings") },
  ollama = {},
}

--- Providers of a plugin with paths of its own. Nothing is known of a service of
-- the workspace: it answers itself what it does not serve.
local function own_providers(config)
  local list = {}
  for i, item in ipairs(config.providers) do
    local known = _M.KNOWN[item.provider] or {}
    list[i] = {
      service = item.provider,
      secret = item.secret or known.has_key and item.provider or nil,
      models = item.models,
      serves = known.serves,
      stream_usage = not known.silent,
    }
  end
  return list
end

--- The service of the route, then the ones that replace it.
local function service_providers(config)
  local allowed
  for _, model in ipairs(config.models) do
    allowed = allowed or {}
    allowed[model] = true
  end
  local list = {
    { secret = config.secret, aliases = config.aliases, allowed = allowed, stream_usage = config.stream_usage },
  }
  -- A configuration saved before version 0.5.0 does not have this field.
  for i, item in ipairs(config.fallbacks or {}) do
    list[i + 1] = {
      service = item.service,
      secret = item.secret,
      models = next(item.models) and item.models,
      stream_usage = item.stream_usage,
    }
  end
  return list
end

function _M.prepare(config)
  return config.providers and own_providers(config) or service_providers(config)
end

--- Names of the models that clients may ask for, or nil when it is not limited.
function _M.models(providers)
  local names, seen = {}, {}
  for _, provider in ipairs(providers) do
    for name in pairs(provider.models or {}) do
      if not seen[name] then
        seen[name] = true
        names[#names + 1] = name
      end
    end
  end
  table.sort(names)
  return names[1] and names or nil
end

--- Key of a provider. Returns false when the gateway should have one and does not.
local function key_of(provider)
  local secret = provider.secret and soaig.secrets.get(provider.secret)
  if provider.secret and not secret then
    soaig.log.error("llm-proxy: no secret named ", provider.secret, " in SOAIG_SECRETS_DIR for this workspace")
    return false
  end
  return secret
end

--- Model to ask a provider for, or nil when it cannot take the call. `main` is the
-- one of the first provider that can.
local function model_of(provider, asked, main)
  if provider.aliases then
    local model = provider.aliases[asked] or asked
    return (not provider.allowed or provider.allowed[model]) and model or nil
  end
  if provider.models then
    return provider.models[asked] or provider.models[main or asked]
  end
  return main or asked
end

--- Providers that serve the operation, or all of them without one.
local function serving(providers, operation)
  local list = {}
  for _, provider in ipairs(providers) do
    if not operation or not provider.serves or provider.serves[operation] then
      list[#list + 1] = provider
    end
  end
  return list
end

--- Pairs of a provider and the model to ask it for, for the ones that have it.
local function having(providers, operation, asked)
  local list, main = {}, nil
  for _, provider in ipairs(providers) do
    local model = model_of(provider, asked, main)
    main = main or model
    -- The vectors of two models cannot be compared: an index would silently break.
    if model and (operation ~= "embeddings" or model == main) then
      list[#list + 1] = { provider = provider, model = model }
    elseif provider.aliases then
      -- The models that the service of the route allows are for all of them.
      break
    end
  end
  return list
end

--- Pairs of a provider and its model, or nil and the reason when there is none.
local function candidates(providers, operation, asked)
  local list = serving(providers, operation)
  if not list[1] then
    return nil, "unknown_endpoint"
  end
  if not asked then
    for i, provider in ipairs(list) do
      list[i] = { provider = provider }
    end
    return list
  end
  list = having(list, operation, asked)
  if not list[1] then
    return nil, "model_not_allowed"
  end
  return list
end

--- Providers that can take a call, in order, as a list of { service, stream_usage,
-- secret, model }. Without `operation`, any of them can. Without `asked`, the call
-- names no model. Returns nil and the reason when there is none.
function _M.takers(providers, operation, asked)
  local found, reason = candidates(providers, operation, asked)
  if not found then
    return nil, reason
  end
  local list = {}
  for _, candidate in ipairs(found) do
    local provider, secret = candidate.provider, key_of(candidate.provider)
    if secret ~= false then
      list[#list + 1] = {
        service = provider.service, stream_usage = provider.stream_usage, secret = secret, model = candidate.model,
      }
    end
  end
  if not list[1] then
    return nil, "provider_key_missing"
  end
  return list
end

return _M
