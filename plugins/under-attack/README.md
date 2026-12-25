# under-attack

Keeps your API available for the clients that have a key, while an attack goes on. The others are slowed down, or refused. It stops by itself.

```yaml
plugins:
  - name: under-attack
    plugin: under-attack
    config:
      ends_at: "2030-01-31T18:00:00Z"
```

In the portal, the button **Under attack…** of the page Security writes this for you. Every option is in [`schema.json`](schema.json).

## Who has a key

- A client that [`key-auth`](../key-auth), [`jwt`](../jwt) or [`oidc`](../oidc) accepted. A valid token is enough, even when it belongs to no consumer (`consumer_required: false`).
- On a route that asks for no key, a client that sends a valid API key of the workspace in one of the `header_names` all the same. Give keys to your clients before you need them.
- An address of the list `never`.

They pass as usual, with their usual limits.

## What happens to the others

| Case | Answer |
| --- | --- |
| More than `requests` in 10 seconds, or `connections` at the same time, from one address | 429 |
| More than `total` in one second, from all the addresses | 503 |
| `refuse: true` | 503, for every request |

The code is always `under_attack`. The windows are fixed: up to twice the limit may pass around the change of window.

A private address, such as `10.0.0.7`, only shares the `total` unless you set `private_addresses`. Behind a load balancer, set `SOAIG_TRUSTED_PROXIES` first: without it, every client has the same address.

With its option `refusals`, the plugin [`ban`](../ban) refuses for a while an address that insists.

## When it stops

At `ends_at`, on the clock of each gateway, even when the control plane is down. Without `ends_at`, when you turn the plugin off. Once it is over, it stays in the configuration without effect.

## Metrics

`soaig_under_attack_refused_total` counts the refused requests by `workspace`.

## Limits

- Each gateway counts alone.
- The routes that need a key already refuse the clients without one, with a 401: this plugin changes nothing there.
- An attack that fills your Internet connection must be stopped before it reaches the gateway, by your host or by a service such as Cloudflare.
