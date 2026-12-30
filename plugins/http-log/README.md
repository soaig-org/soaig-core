# http-log

Sends an entry for each request to Splunk, to Datadog or to any HTTP server. An entry holds no header, no query parameter and no body: for these, use [`fluent-bit`](../fluent-bit).

```yaml
plugins:
  - name: logs
    plugin: http-log
    config:
      url: https://logs.example.com/soaig
```

The server receives a JSON array in a `POST` request. Every option is in [`schema.json`](schema.json).

## The token

Put the token of the receiver in the file `SOAIG_SECRETS_DIR/<workspace>/<name>` of each gateway, and the name of this file in `secret`. A change of the file is applied within 10 seconds. A token in `headers` works too, but everyone who reads the configuration sees it.

The token goes in the header `Authorization`, after the word `Bearer`. `header_name` and `scheme` change both.

## Splunk

Create a token of the HTTP Event Collector, without indexer acknowledgment, then:

```yaml
config:
  url: https://splunk.example.com:8088/services/collector/event
  format: splunk
  secret: splunk
```

The entries have the source `soaig` and the sourcetype `soaig:access`. Their `host` is the domain of the request. The certificate of Splunk must be valid for the gateway: the one that Splunk creates by itself is refused.

## Datadog

Create an API key, then use the address of [your site](https://docs.datadoghq.com/getting_started/site/):

```yaml
config:
  url: https://http-intake.logs.datadoghq.eu/api/v2/logs
  format: datadog
  secret: datadog
```

The key goes in the header `DD-API-KEY`. The entries have the source `soaig` and the service `soaig`, and their fields are under `soaig`: search `@soaig.status:403`, for instance.

## What an entry holds

```json
{
  "started_at": 1767225600.123, "duration": 0.012, "request_id": "…", "client": "192.0.2.1",
  "method": "POST", "host": "api.example.com", "path": "/orders", "status": 201,
  "bytes_received": 214, "bytes_sent": 187,
  "workspace": "default", "route": "orders", "service": "orders", "consumer": "shop",
  "upstream": "10.0.0.2:8080", "upstream_duration": 0.009
}
```

Other plugins add what they found, such as `country` with [`geoip`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/geoip) or `waf` with [`waf`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/waf).

## Send only a share of the successes

On a busy gateway, sending everything costs throughput, and products such as Splunk and Datadog bill what they receive. This keeps one success in ten, and every error:

```yaml
config:
  url: https://logs.example.com/soaig
  sampling_ratio: 0.1
```

These requests are always sent: those with a status of 400 or more, the failed gRPC calls, those that a plugin such as `waf` found suspicious, and those that a second service answered after the failure of the first. `0` sends nothing else.

A success then has the field `sampling_ratio`, so that the totals can still be computed: it counts for 1 divided by this number, and an entry without the field counts for 1. In Splunk:

```text
sourcetype="soaig:access" | eval requests=1/coalesce(sampling_ratio, 1) | stats sum(requests) by route
```

The totals are then estimates. `prometheus` counts every request.

## Effect on the traffic

Entries leave in batches, after the response. When the receiver is slow or down, each worker keeps up to 10,000 entries for five minutes. What does not fit, waits longer, or is refused three times, for instance for a wrong token, is dropped and counted in `soaig_queue_dropped_total`.
