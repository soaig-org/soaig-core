# Public demonstration

One image that holds a gateway, its control plane, their database and a sample API, for people who want to see Soaig before they install it. They can read everything and change nothing.

```bash
./start.sh --demo      # builds the images from the sources, then http://localhost:8080
./start.sh test demo   # checks what a visitor can do
```

The home page gives visitors a button that opens the portal, and three things to try: call the API with a key, attack it, connect an AI agent to it.

## What visitors find

| Part | Content |
| --- | --- |
| Workspace `default` | A bookshop: keys, groups, quotas, a firewall with bans, a service that is down and another that sometimes fails. See [`bookshop.yaml`](bookshop.yaml) |
| Workspace `assistant` | A false model with a token budget for each person, and the catalog as MCP tools. See [`assistant.yaml`](assistant.yaml) |
| Traffic | Four requests per second, invented by [`traffic.lua`](traffic.lua). The attackers have addresses kept for documentation, which belong to nobody |

## What protects it

- [`nginx.conf`](nginx.conf) is the only way in. It refuses everything but reading, with a limit of requests for each visitor. Behind it, the visitors are the user `demo`, with the role `viewer`: the control plane refuses the writes too.
- Every secret is new at each start. No page shows one, and the token of the administrator is lost once the demonstration is ready. The API keys in this folder open nothing else.
- What a visitor writes does not reach the other ones: the portal shows neither their real address, replaced by one of 198.18.0.0/15, nor any text of their requests.
- The container runs without any right, on a read-only disk, with limits of memory and processes. In [`compose.yaml`](compose.yaml), it has no way out to the internet and starts again as new every day.

## Put it online

The configuration uses plugins that came after the version 0.4.0. Until the next one is published, build the images from the sources with `./start.sh --demo`, which names them as below.

On a server with Docker, whose name leads to it and whose ports 80 and 443 are open:

```bash
export SOAIG_GATEWAY_IMAGE=soaig-gateway:local SOAIG_CONTROL_PLANE_IMAGE=soaig-control-plane:local
DEMO_DOMAIN=demo.example.com docker compose -f deploy/demo/compose.yaml up --build --detach
```

[Caddy](https://caddyserver.com) gets the certificate by itself. Elsewhere, any host that runs one container works: the image listens on port 8080 and stores nothing.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DEMO_TRUSTED_PROXIES` | | Addresses of the proxy in front, whose `X-Forwarded-For` is believed. Without it, all the visitors behind a proxy share one limit |
| `DEMO_LIFETIME` | | Time before the container stops, such as `1d`. Docker then starts it again, with a policy such as `--restart always` |
