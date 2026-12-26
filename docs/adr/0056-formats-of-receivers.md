# 0056. Send to Splunk and Datadog with formats, not with a plugin for each

## Context

`http-log` sends a JSON array to any address. The HTTP Event Collector of Splunk wants an envelope around each event, and the logs API of Datadog a field `message` and the header `DD-API-KEY`. The token of the receiver was in the headers of the configuration, where everyone who reads the workspace sees it.

A plugin for each product would repeat the same queue, the same options and the same tests, and one more product would be one more plugin to maintain.

## Decision

- The SDK has `soaig.receiver`: it sends entries in one of three formats, `json`, `splunk` and `datadog`. A format is an envelope, a header and the word before the token.
- `http-log` has the option `format`. `json` stays the default, and sends what it always did.
- The token is a `secret`, read from a file as in [ADR 0012](0012-secrets-in-files.md). `headers` stays, for a configuration that exists and for headers that are not secret.
- Metrics and traces need no format: Datadog and Splunk read the ones of `prometheus` and `opentelemetry` with their own agent or an OpenTelemetry Collector.

## Consequences

- A product that accepts a JSON array works without any change of Soaig.
- A product that wants its requests signed, or an access token that expires, does not fit a format. It goes through a collector such as Fluent Bit.
- A gateway that does not have the secret still sends, without a token. The receiver refuses the entries, and `soaig_queue_dropped_total` counts them.
