# ban

Refuses for a while the addresses that attack again and again. The plugin [`waf`](../waf) finds the attacks and refuses them one by one. This one counts them by address, and closes the door to the ones that insist. It can do the same with the addresses that [pass their limits](#ban-the-addresses-that-pass-their-limits) again and again.

```yaml
plugins:
  - name: firewall
    plugin: waf
    route: orders
    config:
      mode: block
  - name: ban
    plugin: ban
    config:
      attacks: 10
      period: 600
      duration: 3600
```

With these values, which are the default ones, an address whose 10 requests were refused as attacks in 10 minutes is banned for an hour. Every option is in [`schema.json`](schema.json).

## What counts

- Only the attacks that `waf` refuses, in its mode `block`. In the mode `detect` it may be wrong, so nobody is banned. Without `waf` nor `refusals`, this plugin does nothing.
- `waf` and `ban` must both run on the route that is attacked. The attacks on several routes of a workspace add up.
- A ban applies to the whole workspace: every route where `ban` runs refuses the address, before the authentication, with a 403 and the code `address_banned`. Without `route` nor `service`, the plugin runs on all of them.
- An IPv6 client usually has a whole network. Its /64 is counted and banned together.

The first ban lasts `duration`, the next ones twice as long each time, up to `max_duration`. For a ban of 24 hours from the first time, set `duration: 86400`. An address that stays calm for `max_duration` after a ban starts again from the first duration.

## Ban the addresses that pass their limits

A client that sends too many requests gets a 429 for each of them, from [`rate-limiting`](../rate-limiting), [`connection-limiting`](../connection-limiting) or [`under-attack`](../under-attack). With `refusals`, this plugin bans it when it goes on:

```yaml
plugins:
  - name: speed
    plugin: rate-limiting
    config:
      by: ip
      limits: [{ window: minute, limit: 600 }]
  - name: ban
    plugin: ban
    config:
      refusals: 1000
      period: 600
```

Here an address may send 600 requests a minute, and is banned after 1000 requests over this limit in 10 minutes. A ban costs the gateway less than a 429: nothing else runs, neither the authentication nor the counters.

- Only the limits by address count: `by: ip`, the requests without consumer or header when `by` is `consumer` or `header`, and `connection-limiting`. A consumer that used up its quota is known: no address is banned for it. Nor for a limit `by: route`, which refuses everybody.
- `refusals` has no default value. A program with a mistake may repeat its requests, and a company may have one address for all its employees: start high.
- The attacks and the requests over a limit are counted apart.
- With AbuseIPDB, the score must confirm this ban too, but the address is never reported: passing a limit is not always an attack.

## Before you turn it on

- **Behind a load balancer, set `SOAIG_TRUSTED_PROXIES`.** Without it, every client has the address of the load balancer. A private address, such as `10.0.0.7`, is never banned unless you set `private_addresses`, but the public address of a proxy would be.
- Put in `never` the addresses that you cannot afford to refuse: your offices, your partners, your monitoring. Many people may share one address, such as those of a company.
- Look at what `waf` finds first, and add the exceptions for the harmless requests.

## See the bans and lift them

The page Security of the portal lists the banned addresses, with a button to lift a ban. The Admin API does the same:

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:8001/v1/bans?workspace=default
curl -X DELETE -H "Authorization: Bearer $TOKEN" http://localhost:8001/v1/workspaces/default/bans/203.0.113.7
```

The address is counted from zero again. Without control plane, add it to `never`.

## Several gateways

With `SOAIG_REDIS_URL`, the gateways count together, and a ban decided by one applies to the others about a second later. It also survives a restart. When Redis does not answer, each gateway goes on with the bans that it knows, and shares the new ones later. Without Redis, each gateway counts and bans alone, and forgets its bans when it restarts.

## Ask AbuseIPDB first

[AbuseIPDB](https://www.abuseipdb.com) is a public list of the addresses that attack. Get an API key there, write it in a file of `SOAIG_SECRETS_DIR`, in the folder of the workspace, and give the name of this file:

```yaml
config:
  abuseipdb:
    secret: abuseipdb
    score: 80
    report: true
```

- The ban is confirmed when the score of the address reaches `score`. With `score: 0`, the address is banned without asking.
- With `report`, which is off by default, the address is reported once it made enough `attacks`, even if its score did not confirm the ban. The report is public. It holds the address, the number of attacks, and the kinds and numbers of the OWASP rules. It holds nothing of the request nor of your service: no path, no value, no header, no name of your own rules.
- When AbuseIPDB does not answer, or when the quota of your account is used up, nobody is banned. The attacks are still refused by `waf`, and the reason is in the logs of the gateway.
- No request waits for AbuseIPDB. Each address is checked and reported once an hour at most by gateway.
- Private addresses are never sent.

The gateway must reach `api.abuseipdb.com`.

## Metrics

`soaig_bans_total` counts the bans, and `soaig_banned_requests_total` the requests refused because of them, both by `workspace`.

## Limits

- Each gateway keeps its bans in 4 MB of memory. When it is full, the oldest are forgotten. The Admin API shows the 1000 latest of each gateway.
- The gateways exchange their counts several times a second, not at each request: an address may pass the number of `attacks` by a few before its ban.
- An attacker with many addresses is banned one address at a time. `waf` still refuses each attack.
