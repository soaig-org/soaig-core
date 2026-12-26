# siem

Sends the attacks and the refused accesses to the SIEM of a security team, as [OCSF](https://ocsf.io) events. Soaig does not analyze them: it gives them to the product that does. The control plane sends the sign-ins, the audit log and the problems by itself, with `SOAIG_SIEM_URL`.

```yaml
plugins:
  - name: siem
    plugin: siem
    config:
      url: https://splunk.example.com:8088/services/collector/event
      format: splunk
      secret: splunk
```

`format`, `secret`, `header_name` and `scheme` work as in [`http-log`](../http-log), which says how to connect Splunk and Datadog. With `json`, the default, any server that accepts a JSON array works. Every option is in [`schema.json`](schema.json).

## What is sent

`events` chooses, and takes the first three by default:

| Value | Requests |
| --- | --- |
| `attack` | What [`waf`](../waf) found suspicious, refused or not |
| `unauthorized` | Refused by the gateway with the status 401, for instance for a wrong key |
| `forbidden` | Refused by the gateway with the status 403, for instance by [`acl`](../acl) or [`ip-restriction`](../ip-restriction) |
| `banned` | Refused by [`ban`](../ban) |
| `over_limit` | Refused by [`rate-limiting`](../rate-limiting) or [`connection-limiting`](../connection-limiting) |
| `under_attack` | Refused by [`under-attack`](../under-attack) |

The last three can be a great many during a flood. A 401 or a 403 that comes from the service is not sent, and neither is a request that matches no route: no plugin runs for it.

## The event

One class of OCSF 1.4.0, [HTTP Activity](https://schema.ocsf.io/1.4.0/classes/http_activity) with the profile Security Control:

```json
{
  "class_uid": 4002, "category_uid": 4, "activity_id": 3, "type_uid": 400203,
  "time": 1767225600500, "severity_id": 3, "is_alert": true,
  "action_id": 2, "disposition_id": 2,
  "metadata": {
    "version": "1.4.0", "profiles": ["security_control"], "event_code": "attack", "uid": "…",
    "product": { "name": "Soaig", "vendor_name": "Soaig", "version": "…" }
  },
  "src_endpoint": { "ip": "192.0.2.1", "location": { "country": "FR" } },
  "dst_endpoint": { "hostname": "api.example.com", "svc_name": "orders" },
  "http_request": { "uid": "…", "http_method": "GET", "url": { "hostname": "api.example.com", "path": "/orders" } },
  "http_response": { "code": 403 },
  "firewall_rule": { "uid": "942100", "name": "SQL Injection Attack Detected via libinjection" },
  "unmapped": { "workspace": "default", "route": "orders", "consumer": "shop", "finding": "attack", "score": 5, "rules": [] }
}
```

- `metadata.event_code` holds the value of `events`.
- `action_id` is 2 for a refused request, and 3 for one that was only observed.
- An attack has the severity 3, Medium, and the rest 2, Low.
- The country comes from [`geoip`](../geoip), when the route uses it.
- `unmapped` holds what OCSF has no field for. `rules` lists every rule that matched, with the names of the fields.

An event never holds a body, a query parameter, a header or a key.

## Losses

Events wait in memory when the SIEM is down: up to 10,000 for each worker, for five minutes. What is lost after that is counted in `soaig_queue_dropped_total{plugin="siem"}`: alert on it.
