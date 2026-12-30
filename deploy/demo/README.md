# Public demonstration

One image that holds a gateway, its control plane, their database and a sample API, for people who want to see Soaig before they install it. They can read everything and change nothing. It is online on [demo.soaig.org](https://demo.soaig.org/).

```bash
./start.sh --demo      # builds the images from the sources, then http://localhost:8080
./start.sh test demo   # checks what a visitor can do
```

The home page gives visitors a button that opens the portal in another tab, plays the clients of the bookshop until it is closed, and gives three things to try: call the API with a key, attack it, connect an AI agent to it.

## What visitors find

| Part | Content |
| --- | --- |
| Workspace `default` | A bookshop: keys, groups, quotas, two servers for the books behind an upstream, and a firewall with bans. See [`bookshop.yaml`](bookshop.yaml) |
| Workspace `assistant` | A false model with a token budget for each person, and the catalog as MCP tools. See [`assistant.yaml`](assistant.yaml) |
| Marketplace | The catalog of the plugins, as it was when the image was built. Nobody can install one |
| Traffic | Random requests, attacks included, that the home page asks for while a visitor keeps it open. See [`traffic.lua`](traffic.lua). The demonstration sends nothing by itself |

## What protects it

- [`nginx.conf`](nginx.conf) is the only way in. It refuses everything but reading, with a limit of requests for each visitor. Behind it, the visitors are the user `demo`, with the role `viewer`: the control plane refuses the writes too.
- Every secret is new at each start. No page shows one, and the token of the administrator is lost once the demonstration is ready. The API keys in this folder open nothing else.
- What a visitor writes does not reach the other ones: the portal shows neither their real address, replaced by one of 198.18.0.0/15, nor any text of their requests.
- The clients that the home page plays are invented, and the browser cannot choose what they send. The attackers have addresses kept for documentation, so nobody is banned for them. A visitor gets 2 of these requests each second, and all of them together 10.
- The container runs without any right, on a read-only disk, with limits of memory and processes. In [`compose.yaml`](compose.yaml), it has no way out to the internet and starts again as new every day.

## Put it online

The demonstration needs Docker 28 or a later version. Its image, `ltoinel/soaig-demo`, is on Docker Hub from the version 0.9.0, for amd64 and arm64. [Caddy](https://caddyserver.com) stands in front of it.

Send the name to your server in the DNS, and keep the demonstration away from the rest of your network: only the ports below lead to it. Copy [`compose.yaml`](compose.yaml) on it, and nothing else of this repository.

When the ports 80 and 443 of the server are free and open to the internet, Caddy gets the certificate by itself:

```bash
DEMO_DOMAIN=demo.example.com docker compose up --detach
```

When another proxy already holds them, copy [`compose.behind-proxy.yaml`](compose.behind-proxy.yaml) too. Your proxy keeps the certificate and sends the name to `http://127.0.0.1:8080`, with the address of the visitor in `X-Forwarded-For`:

```bash
DEMO_DOMAIN=:80 docker compose -f compose.yaml -f compose.behind-proxy.yaml up --detach
```

`DEMO_LISTEN` changes this address. If the proxy runs on another machine, give the private address of the server, such as `DEMO_LISTEN=192.168.1.20:8080`.

To update, run the same command with `--pull always`.

Elsewhere, any host that runs one container works: the image listens on port 8080 and stores nothing.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DEMO_TRUSTED_PROXIES` | | Addresses of the proxy in front, whose `X-Forwarded-For` is believed. Without it, all the visitors behind a proxy share one limit |
| `DEMO_LIFETIME` | | Time before the container stops, such as `1d`. Docker then starts it again, with a policy such as `--restart always` |
