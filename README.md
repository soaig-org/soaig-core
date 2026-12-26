<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/soaig-org/.github/main/assets/soaig-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/soaig-org/.github/main/assets/soaig-logo.svg" width="120" alt="Soaig">
  </picture>
</p>

# Soaig, the 3A gateway: API / AI / APP

[![Product: Soaig](https://img.shields.io/badge/product-Soaig-1B1F3B)](https://soaig.org)
[![Version](https://img.shields.io/github/v/release/soaig-org/soaig-core?label=version&color=1B1F3B)](https://github.com/soaig-org/soaig-core/releases/latest)
[![CI](https://github.com/soaig-org/soaig-core/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/soaig-org/soaig-core/actions/workflows/ci.yml?query=branch%3Amain)
[![Go coverage](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fsoaig-org%2Fsoaig-core%2Fbadges%2FGo.json)](https://github.com/soaig-org/soaig-core/actions/workflows/badges.yml)
[![Lua coverage](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fsoaig-org%2Fsoaig-core%2Fbadges%2FLua.json)](https://github.com/soaig-org/soaig-core/actions/workflows/badges.yml)

[Soaig](https://soaig.org), “So AI Gateway”, is the minimalist API Gateway + APP Gateway + AI Gateway + WAF. First an API gateway that keeps its promises, with a web application firewall inside, then the same rules for your AI agents.

This repository is its core, open source like the rest. One gateway for three kinds of traffic:

- **API**: authentication, quotas, metrics and a [web application firewall](#stop-the-attacks) in front of your APIs.
- **AI**: your APIs become [tools for AI agents](#offer-an-api-to-ai-agents) over MCP, and the calls to LLM providers get a budget of tokens for each consumer.
- **APP**: with [MCP Apps](https://modelcontextprotocol.io/extensions/apps/overview), the answer of a tool opens as a table or as fields inside the chat applications that support them.

OpenResty and Lua are on the path of the requests, a control plane in Go and PostgreSQL behind.

[Live demo](https://demo.soaig.org/portal/) · [Documentation](https://soaig.org/docs/) · [Roadmap](https://soaig.org/roadmap/) · [Discord](https://discord.gg/WNWESv4jex) · [All repositories](https://github.com/soaig-org)

> [!WARNING]
> Soaig is not ready for production before version 1.0. The versions until then are there to try it.

## Try it

The [live demo](https://demo.soaig.org/portal/) is a real gateway in front of a sample API, that you can only read: nothing to install.

On your machine, Docker is the only requirement.

```bash
git clone https://github.com/soaig-org/soaig-core
cd soaig-core
./start.sh
curl -H 'X-API-Key: demo-key-do-not-use-in-production' http://localhost:8000/orders/42
```

This starts a gateway, the control plane, PostgreSQL, Valkey and a test API, with the configuration of [`examples/orders.yaml`](examples/orders.yaml): one route, an API key, a quota and metrics.

`./start.sh --standalone` starts the gateway alone, on the same file and without database. `./start.sh help` lists the other commands.

`./start.sh --demo` starts a demonstration that visitors can only read. [`deploy/demo`](deploy/demo) tells how to put it online.

## Run a release

The images are on Docker Hub, for amd64 and arm64: [`ltoinel/soaig-gateway`](https://hub.docker.com/r/ltoinel/soaig-gateway) and [`ltoinel/soaig-control-plane`](https://hub.docker.com/r/ltoinel/soaig-control-plane). A gateway needs nothing else than a file. This one publishes httpbin.org on `/httpbin`:

```bash
cat > soaig.yaml <<'EOF'
format: soaig/v1
services:
  - { name: httpbin, protocol: https, host: httpbin.org }
routes:
  - { name: httpbin, service: httpbin, paths: [/httpbin] }
EOF
docker run --rm -p 8000:8000 -e SOAIG_CONFIG=/soaig.yaml -v "$PWD/soaig.yaml:/soaig.yaml:ro" ltoinel/soaig-gateway
curl http://localhost:8000/httpbin/get # in another terminal
```

`soaigctl`, for Linux, macOS and Windows, is attached to each [release](https://github.com/soaig-org/soaig-core/releases).

## Stop the attacks

The plugin [`waf`](plugins/waf) is a web application firewall. It recognizes attacks such as SQL injections and scripts with the rules of the [OWASP Core Rule Set](https://coreruleset.org), run by an engine in Rust inside the image of the gateway: there is nothing else to install. Turn it on for a route, a service or a whole workspace:

```yaml
plugins:
  - name: firewall
    plugin: waf
    route: httpbin
    config: { mode: detect }
```

`detect` refuses nothing and writes the attacks in the logs. The page **Security** of the portal shows them, and ignores a rule that takes a harmless request for an attack. Then change to `block`. You can also add [your own rules](https://soaig.org/plugins/security/#add-your-own-rules), and the plugin [`ban`](plugins/ban) refuses for a while the addresses that insist.

An inspection takes time: turn it on route by route, where it is useful. [The page of the WAF](https://soaig.org/waf/) shows what it finds, an attack to try and what it costs.

## Update

Start the images of the new version, the control plane first. It updates the schema of the database by itself when it starts, in one transaction: if that fails, nothing changes and it does not start. Several instances can start together, and the gateways keep serving meanwhile.

Save the database before, for example with `pg_dump`: going back to an older version is not supported once the schema has changed.

The portal shows the version of each gateway, and which ones are older than the control plane. For an alert, let Prometheus read `/metrics` on the port of the Admin API, with the token of a user. It counts the gateways without cluster, and the ones of the clusters where this user reads a workspace. The role `viewer` in one workspace of each cluster is enough, and a token with the scope `monitoring` reads nothing else.

```yaml
scrape_configs:
  - job_name: soaig-control-plane
    authorization: { credentials_file: /etc/prometheus/soaig-token }
    static_configs:
      - targets: [control-plane:8001]
```

`soaig_gateways_to_upgrade` counts these gateways by cluster. This rule leaves an hour to update them:

```yaml
groups:
  - name: soaig
    rules:
      - alert: SoaigGatewaysToUpgrade
        expr: max by (cluster) (soaig_gateways_to_upgrade) > 0
        for: 1h
```

## Watch the load

A worker of nginx uses one CPU: it can be full while the machine looks idle. The portal shows the load of each worker and warns about the gateways that are saturated. The status port of the gateway gives the same figures to Prometheus, over the last minute:

| Metric | Meaning |
| --- | --- |
| `soaig_worker_cpu_ratio` | Share of one CPU that the worker uses |
| `soaig_worker_event_loop_lag_seconds`, `soaig_worker_event_loop_lag_max_seconds` | How long an event, such as a new request, waits for the worker: average and maximum |
| `soaig_worker_saturated` | 1 when the worker used 90% of a CPU or made events wait for 10 ms on average, or when it is stuck |
| `soaig_node_connections_active`, `soaig_node_connections_limit` | Connections of the clients, and what the workers can hold. A request on its way to a service takes a second one: clients are refused before they hold half of them |

```yaml
      - alert: SoaigWorkerSaturated
        expr: max by (instance) (soaig_worker_saturated) > 0
        for: 5m
      - alert: SoaigConnectionsNearLimit
        expr: soaig_node_connections_active / soaig_node_connections_limit > 0.4
        for: 5m
```

Then add workers with `SOAIG_WORKERS` if CPUs are free, or a gateway. For the connections alone, raise `SOAIG_WORKER_CONNECTIONS`.

## Find the problems

With `SOAIG_MONITORING=on`, the control plane looks for problems every 10 seconds: a cluster without gateway, a gateway that is silent, saturated or refuses its configuration, a service that fails, a wave of attacks, attacks that are only detected, many bans, wrong passwords, a refused gateway, a new administrator, a token budget that is nearly used, a certificate that expires within 14 days, or an automatic one that cannot be obtained. This covers the certificates of the workspaces, the ones that the gateways read from files, and the ones that link the gateways and the control plane. For these last ones, the warning comes in the last third of their life when it is shorter than 14 days. `GET /v1/problems` lists them, and `soaig_problems` counts them on `/metrics`:

```yaml
      - alert: SoaigProblem
        expr: sum by (kind, workspace, cluster) (soaig_problems{severity="critical"}) > 0
      - alert: SoaigControlPlaneSilent
        expr: absent(up{job="soaig-control-plane"} == 1)
        for: 2m
```

The control plane can also send them by email: one when a problem begins, one when it ends. Give it a server with `SOAIG_SMTP_SERVER` and `SOAIG_SMTP_FROM`, then choose who receives the problems of a workspace, or everything with `/v1/alerts`. Each new address receives a first email, which proves that they leave:

```bash
curl -X PUT http://localhost:8001/v1/workspaces/default/alerts -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"addresses":["team@example.com"],"min_severity":"critical"}'
```

### Status page

An administrator can publish the state of some services of a workspace. Anybody who has the link reads the page, without an account: the state now, the availability of the last 30 days and the incidents, under the names that you choose.

```bash
curl -X PUT http://localhost:8001/v1/workspaces/default/status-page -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"title":"My shop","time_zone":"Europe/Paris","services":[{"service":"orders","name":"Payment"}]}'
```

The answer has the `path` of the page, such as `/status/<token>`. Let your reverse proxy open `/status/` to the public, and nothing else of this port. `DELETE` on the same address closes the page, and its link never works again.

### Agents

An AI agent can look for the cause. `SOAIG_MCP=on` opens `/mcp` on the port of the Admin API, over the [Model Context Protocol](https://modelcontextprotocol.io), with six tools that only read: problems, gateways, services, attacks, changes and token budgets. Give the agent a token of a user that opens nothing else, with the scope `monitoring`:

```bash
curl http://localhost:8001/v1/me/tokens -H "Authorization: Bearer $TOKEN_OF_THE_USER" \
  -d '{"name":"agent","scope":"monitoring","expires_at":"2027-06-30T00:00:00Z"}'
claude mcp add --transport http soaig http://localhost:8001/mcp --header "Authorization: Bearer $TOKEN_OF_THE_AGENT"
```

The agent sees the workspaces that this user reads. The answers never hold the path or the fields of a request, which an attacker could fill with instructions. The server also offers the events `problem.opened` and `problem.closed`, for the agents that know the [Events](https://github.com/modelcontextprotocol/modelcontextprotocol) extension, still in beta. The others call `list_problems` on a schedule.

## Change the configuration

In the portal, on <http://localhost:8001/portal/>. It shows the traffic of the gateways and edits their configuration. To create the first users, sign in with the administrator token: `SOAIG_ADMIN_TOKEN` in `deploy/dev/.env`.

Through the [Admin API](api/openapi.yaml):

```bash
export SOAIG_ADMIN_TOKEN=$(sed -n 's/^SOAIG_ADMIN_TOKEN=//p' deploy/dev/.env)
curl -X POST http://localhost:8001/v1/workspaces/default/services \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"name": "httpbin", "protocol": "https", "host": "httpbin.org"}'
```

Or with a file kept in Git: `soaigctl apply --dry-run soaig.yaml`, then `soaigctl apply soaig.yaml`.

To stop the traffic of a route or of a service for a while, set `enabled: false` on it. The gateway then answers its requests with a 503, and no other route takes them. A gateway of version 0.4.0 or earlier ignores this field: update every gateway first.

The plugins of a request run in an order that comes from their type, whether they are set on the workspace, on a service or on a route: `key-auth` (1000) before `rate-limiting` (900), for example. When the same plugin is set in several places, only the most specific settings apply. To change the order, give a plugin a `priority`, from 1 to 10000, the highest first:

```yaml
plugins:
  - {name: quota, plugin: rate-limiting, route: orders, priority: 1100, config: {by: ip, limits: [{window: minute, limit: 60}]}}
```

This quota also counts the requests that `key-auth` then refuses. Be careful with what depends on another plugin: before `key-auth`, `jwt` or `oidc`, nobody knows the consumer. That is why a plugin limited to a consumer has no `priority`. `GET /v1/plugins` gives the number of each type. A gateway of version 0.4.0 or earlier ignores this field.

### Create the first administrator

Beside the control plane, `soaig-control-plane admin-link` writes a link that opens the portal. Choose a name and a password there:

```bash
docker exec soaig-control-plane soaig-control-plane admin-link
```

The link works once, for an hour. The same command helps an administrator who lost a password: with the name of an account that exists, it gets the new password and all the rights, and loses its authenticator application. `SOAIG_PUBLIC_URL` gives the link its address. Without it, the link opens the portal on the machine itself.

Give each person an account rather than the administrator token. An `editor` changes a workspace, a `viewer` reads it, and the audit log keeps who changed what.

```bash
curl -X POST http://localhost:8001/v1/users \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"name": "ada", "first_name": "Ada", "last_name": "Lovelace", "email": "ada@example.com",
       "password": "change me at once", "roles": {"default": "editor"}}'
curl "http://localhost:8001/v1/audit?workspace=default" -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN"
```

Ada signs in with `ada` or with this email address. The names and the address are optional, and the audit log only tells that they changed.

People can also sign in with the OpenID Connect provider of your company. Set the `SOAIG_OIDC_` variables below, declare `<SOAIG_PUBLIC_URL>/v1/session/oidc/callback` at the provider, then give rights to its groups:

```bash
curl -X PUT http://localhost:8001/v1/groups/platform-team \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"administrator": false, "roles": {"default": "editor"}}'
```

People can also create their own account, with a workspace that they edit. This is off until an administrator opens it to the email addresses of some domains. Each person proves who they are: with a link that they receive by email, or at your identity provider when you have one. The control plane needs `SOAIG_PUBLIC_URL`, and `SOAIG_SMTP_SERVER` with `SOAIG_SMTP_FROM`, or `SOAIG_OIDC_ISSUER`:

```bash
curl -X PUT http://localhost:8001/v1/sign-up \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"enabled": true, "email_domains": ["example.com"], "host_domain": "apis.example.com",
       "plugins": ["key-auth", "rate-limiting"], "cluster": null}'
```

Someone who chooses the name `shop` gets the workspace `shop`, which only serves `shop.apis.example.com`. Point `*.apis.example.com` to the gateways. An `editor` can make the gateways call any address that they reach: only list domains whose people you trust with this network.

An administrator can require a second factor from everyone who signs in with a password, on the page of the users in the portal or through the API:

```bash
curl -X PUT http://localhost:8001/v1/second-factor \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"methods": ["app", "email"]}'
```

- `app` is a code of an authenticator application: Google Authenticator, Microsoft Authenticator or any other that knows TOTP. Each person scans a QR code at their next sign in, and receives ten recovery codes. The control plane needs `encryption.key`, like the certificates below.
- `email` is a code sent to the address of the user. The control plane needs `SOAIG_SMTP_SERVER`.
- With both, people start with the email, and may add an application on the page of their account. It then replaces the email.
- An empty list asks for the password alone, which is the default.

Every change closes the sessions of the others. The people of the identity provider keep the second factor of this provider. The tokens and `SOAIG_ADMIN_TOKEN` work without one: a script cannot answer. For someone who lost their application and their recovery codes, `DELETE /v1/users/ada/authenticator` removes it. If no administrator can sign in any more, use the command `admin-link` above.

Workspaces share the hosts and the paths of the gateways. Without a limit, the route of an `editor` can take the traffic of another workspace. An administrator reserves hosts for a workspace, in the portal or through the API:

```bash
curl -X PUT http://localhost:8001/v1/workspaces/default \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"hosts": ["shop.example.com", "*.shop.example.com"]}'
```

The routes of this workspace that name no host then serve all of these ones, and follow the list when it changes. The others may only name hosts of the list. The other workspaces cannot use them. A list that an existing route breaks is refused. `null` removes the limit. A workspace without list still receives the requests that no other route matches, if it has a route without host: for a complete separation, give a list to every workspace.

Every workspace may use all the plugins. An administrator can choose them, in the portal or with the same operation. What the document does not name stays as it is:

```bash
curl -X PUT http://localhost:8001/v1/workspaces/default \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"plugins": ["key-auth", "rate-limiting"]}'
```

A plugin outside the list is refused, whoever configures it. A list that leaves out a plugin still in use, even disabled, is refused too: delete it from the workspace first. `null` allows every plugin again.

### Give a certificate to a workspace

The gateways serve the hosts of a workspace in HTTPS with its own certificates. An administrator adds one, in PEM, with the ones of its authority after it:

```bash
jq -n --rawfile certificate shop.crt --rawfile private_key shop.key '$ARGS.named' \
  | curl -X PUT http://localhost:8001/v1/workspaces/shop/certificates/main \
      -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" -d @-
```

The certificate must name a host of the workspace: one of its list or, without a list, one that its routes name. It is only used for these hosts, 10 seconds later at most. Another `PUT` replaces it, without a restart. `GET /v1/workspaces/shop/certificates` tells when each one expires, never its private key.

- Start the gateways with `SOAIG_HTTPS=on`, or with a default certificate.
- The private keys are encrypted in the database with `encryption.key`, in the `SOAIG_TLS_DIR` of the control plane. An installation made before this file needs `soaigctl certs` again, with the same options. Keep a copy of it: without this file, the certificates and the authenticator applications must be added again.
- The Admin API refuses a private key that comes in clear from another machine. Open its HTTPS port with `SOAIG_ADMIN_TLS_LISTEN`, or put it behind a proxy with HTTPS that sets `X-Forwarded-Proto`, and name this proxy in `SOAIG_ADMIN_TRUSTED_PROXIES`.

The control plane can also obtain them from [Let's Encrypt](https://letsencrypt.org), and renew them in time:

```bash
curl -X PUT http://localhost:8001/v1/workspaces/shop \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"automatic_certificates":true}'
```

Each host of the workspace gets its own certificate, unless an administrator gave a valid one. Hosts with a wildcard are left out. The same `GET` tells what was obtained, what failed and why, and when the control plane tries again.

- The DNS must lead each host to the gateways, and the port 80 of the Internet to their port 8000: Let's Encrypt checks it there. Start all of them with `SOAIG_HTTPS=on`, or with a default certificate.
- The control plane needs an access to the Internet, the gateways do not.
- This switch accepts the [terms](https://letsencrypt.org/repository/) of Let's Encrypt, which publishes the name of each host that it signs. `SOAIG_ACME_DIRECTORY` chooses another authority.

`soaig_certificate_expiry_timestamp_seconds` tells on `/metrics` when the certificate of each host expires.

### Serve the Ingress objects of Kubernetes

With the [Helm chart](https://github.com/soaig-org/soaig-charts), `gateway.ingress.enabled=true` starts a controller, `soaigctl ingress`. A team then publishes its API with a standard object, and Soaig serves it:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: orders, namespace: shop}
spec:
  ingressClassName: soaig
  tls:
    - {hosts: [shop.example.com], secretName: shop-tls}
  rules:
    - host: shop.example.com
      http:
        paths:
          - {path: /orders, pathType: Prefix, backend: {service: {name: orders, port: {name: http}}}}
```

The controller keeps one workspace, `kubernetes`, in the state of these objects: each port of a service becomes a service named `shop.orders.http`, and each path a route. It also gives the certificate of the secret to the gateways, and follows its renewals within a minute. This works with [cert-manager](https://cert-manager.io), whose solver needs `ingressClassName: soaig`.

- Add the plugins to this workspace or to its services, in the portal or with the Admin API, for example `key-auth` on `shop.orders.http`. The services and the routes themselves only change in Kubernetes: the Admin API refuses anything else with `managed_by_kubernetes`.
- When an object goes away, a service or a route that has plugins is disabled, not removed. When the object comes back, the API has the same protection.
- `kubectl describe ingress` tells what Soaig could not serve, and why. A path whose service does not exist answers 503. The mistake of one object does not stop the others.
- Soaig has no annotation of its own, and ignores the ones of ingress-nginx: it says so in the events of the object. Its plugins do this work.
- When two objects ask for the same host and the same path, the oldest one keeps it. Give a list of hosts to the workspace to choose what the cluster may serve.
- A wildcard such as `*.example.com` also serves `a.b.example.com`, and Kubernetes only asks for the first level. A port whose `appProtocol` is `https` needs a certificate that the gateways trust.
- Without the controller or the control plane, the gateways keep serving.

Update every gateway to 0.8.0 first: an older one reads an exact path as a prefix. The Gateway API of Kubernetes is not supported yet.

### Install a plugin

The control plane installs the plugins of the [marketplace](https://github.com/soaig-org/soaig-marketplace) on every gateway, without a restart. `GET /v1/marketplace` lists them, with their versions, and an administrator chooses:

```bash
curl -X PUT http://localhost:8001/v1/installed-plugins/mock \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"version": "0.1.2"}'
```

Update every gateway to 0.6.0 or later first: an older one does not know the installed plugins, and refuses a configuration that uses them.

Without a version, it is the newest one that works with your Soaig. The control plane and the gateways check the signature of the package. `DELETE` on the same address uninstalls the plugin, unless a configuration or the list of a workspace still names it. Nothing is updated without you: after an update of Soaig, look at the versions of your plugins too. When `third_party` is true, the plugin does not come from Soaig, which is not responsible for its code: install it only if you trust its author.

### Try your own plugin

An administrator can also send a plugin as a file, without a marketplace. Start from the [template](https://github.com/soaig-org/soaig-plugin-template), then make a `.tar.gz` archive with one folder, which has the name of the plugin:

```bash
curl -X POST "http://localhost:8001/v1/installed-plugins?workspace=staging" \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -H "Content-Type: application/gzip" --data-binary @translator.tar.gz
```

Nobody signed this code, and it sees all the traffic of the gateway. A gateway refuses it, unless you add `uploaded` to its settings: `SOAIG_PLUGINS=bundled,installed,uploaded`. On such a gateway, whoever takes the control plane can run code.

- Only the workspaces that you name may use the plugin, or all of them with `workspace=*`. `PUT /v1/installed-plugins/translator/workspaces` changes them.
- Send the file again to replace the plugin, even with the same version. `?dry_run=true` only checks it.
- `soaigctl` checks a file on your machine before it sends it: give it the folder of your plugins in `SOAIG_PLUGINS_DIR`.
- The plugin cannot have the name of an official plugin, nor bring a program.
- A gateway that serves one of these workspaces and does not accept the plugin keeps its previous configuration, and receives no new one as long as a route uses the plugin.
- A plugin that never ends blocks the whole gateway, with all its workspaces. To isolate a test, give it a cluster of its own.

A configuration that a gateway could not run is refused, with the list of its problems. Gateways apply an accepted one within seconds, without dropping requests.

## Add a gateway

The control plane creates its keys at its first start, in `SOAIG_TLS_DIR`: give this folder a volume, and save it with the database. A gateway on another machine then only needs a token, which gives it its name, works once and for an hour:

```bash
export SOAIG_ADMIN_URL=http://localhost:8001 SOAIG_ADMIN_TOKEN=...
soaigctl join-token edge-1
```

```bash
docker run -d --name soaig-gateway --restart unless-stopped -p 8000:8000 \
  -e SOAIG_CONTROL_PLANE=soaig.example.com:8005 \
  -e SOAIG_JOIN_TOKEN=soaig_join_... \
  -v soaig-state:/var/lib/soaig \
  ltoinel/soaig-gateway
```

The gateway obtains its certificate, keeps it in `/var/lib/soaig` and renews it. It needs a new token if it loses this folder, or if it stays stopped until its certificate ends. `POST /v1/join-tokens` does the same as the command.

On a single machine, nobody has to carry a token. Give `SOAIG_JOIN_TOKEN_FILE=/etc/soaig/join/token` to the control plane and to the gateway, with a volume on `/etc/soaig/join` that both share: the control plane writes a new token there every half hour.

To remove a gateway, stop it, then run `soaigctl remove-gateway edge-1`. Its certificate is refused within 20 seconds.

## Share a control plane between projects

One control plane can serve the gateways of a whole company. Each project names its cluster of gateways, and an administrator chooses the workspaces that it serves:

```bash
curl -X PUT http://localhost:8001/v1/clusters/payments \
  -H "Authorization: Bearer $SOAIG_ADMIN_TOKEN" \
  -d '{"workspaces": ["payments"]}'
soaigctl join-token --cluster payments --days 90 payments-2026
```

The gateways of the project start with this token in `SOAIG_JOIN_TOKEN`, as many times as needed until it ends. `DELETE /v1/join-tokens/payments-2026` revokes it, and the gateways that joined stay. You can also give them the certificate that `soaigctl certs --dir tls --cluster payments` writes, with `SOAIG_CLUSTER=payments`. They receive the content of their workspaces and nothing else. Each one adds a random identifier to the name, and `GET /v1/data-planes?cluster=payments` shows their state. A cluster proves its name with its certificate or, in the Kubernetes of the control plane, with the `service_accounts` that an administrator gives it: this needs `SOAIG_KUBERNETES_SERVICE_ACCOUNTS`. A cluster that nobody declared appears in `GET /v1/clusters` when it connects, and receives an empty configuration.

## Refuse a stolen gateway

`soaigctl remove-gateway edge-1` refuses its certificate, and the ones that renewed it. It works for every gateway that has its own certificate.

The gateways of a cluster may share the one that `soaigctl certs` wrote. Revoke the name of the cluster then, beside the authority of the control plane:

```bash
soaigctl certs --dir tls --revoke payments
```

Copy `tls/control-plane/crl.pem` to the `SOAIG_TLS_DIR` of every instance of the control plane. Without restart, its gateways are cut off within 20 seconds and receive nothing more. To replace them under the same name, run `soaigctl certs --dir tls --cluster payments` afterwards.

A gateway that is refused still holds its last configuration: change the keys of the consumers that it served.

With your own authority, put its list of revoked certificates (CRL, in PEM) in this file. The [protocol](docs/protocol.md) between the gateways and the control plane has the details.

## Publish a gRPC service

Give the service the protocol `grpc`, or `grpcs` with TLS. A route takes a whole gRPC service, or one method:

```yaml
format: soaig/v1
services:
  - { name: orders, protocol: grpc, host: orders.internal, port: 50051 }
routes:
  - { name: orders, service: orders, paths: [/shop.v1.Orders] }
  - { name: cancel, service: orders, paths: [/shop.v1.Orders/Cancel] }
```

Clients connect to the port of the gateway, with or without TLS. Streams work in both directions. The keys, the tokens, the groups, the quotas, the logs and the metrics apply, and the refusals are errors of gRPC. The plugins that read or write a body, such as `waf` or `request-size-limiting`, do not work with gRPC: the control plane refuses them on these routes.

`read_timeout` ends a stream when the service sends nothing for 60 seconds. Raise it for the streams that stay silent longer, up to an hour. A health check with `protocol: grpc` calls the standard service `grpc.health.v1.Health`.

## Offer an API to AI agents

The plugin [`mcp`](plugins/mcp) turns the operations of an API into tools for AI agents, over the [Model Context Protocol](https://modelcontextprotocol.io). `soaigctl tools` writes its configuration from an OpenAPI 3 document:

```bash
soaigctl tools orders openapi.yaml > orders-mcp.yaml
```

Review the names and the descriptions, which the models read, and move the plugin to the declarative file of the service. Only the operations that read are enabled. Agents then connect to `/mcp` under the path of the route, such as `http://localhost:8000/orders/mcp`. The authentication, the quotas and the logs of the route apply to them, and a tool never reaches what its client could not call directly.

Some applications, such as ChatGPT and Claude, sign people in with OAuth instead of sending a key. Give the plugin [`jwt`](plugins/jwt) the address that they connect to in `resource`: they then find your identity provider by themselves.

With `view: data`, a tool also gets an interface: the chat applications that support [MCP Apps](https://modelcontextprotocol.io/extensions/apps/overview) show its JSON answer as a table or as fields, inside the conversation. The others show the text.

## How it works

```mermaid
flowchart LR
  user[Portal, CLI, Git, scripts] -->|REST| cp[Control plane]
  cp --> db[(PostgreSQL)]
  cp -->|signed snapshots, gRPC over mTLS| agent
  subgraph Gateway container
    agent[soaig-agent] --> nginx[OpenResty + plugins]
    nginx -->|"requests of the plugin waf"| waf[soaig-waf]
    nginx -->|"bodies of the plugin data-mapper"| mapper[soaig-mapper]
  end
  client[Clients] -->|HTTP| nginx --> api[Your APIs]
```

The gateway serves from memory. When the control plane or the database is down, traffic goes on, and a gateway can even restart. The reasons behind these choices are in [`docs/adr`](docs/adr/README.md).

## What works today

| Area | Available | Not yet |
| --- | --- | --- |
| Routing | Hosts, wildcards, path prefixes, exact paths, methods, headers, gRPC services and methods | TCP services |
| Upstreams | Weights, retries and timeouts by service or route, health checks, largest request body by service, DNS, connection reuse, HTTPS, streams, WebSocket, gRPC | Circuit breaker |
| Plugins | [`key-auth`](plugins/key-auth), [`jwt`](plugins/jwt), [`oidc`](plugins/oidc), [`acl`](plugins/acl), [`rate-limiting`](plugins/rate-limiting), [`connection-limiting`](plugins/connection-limiting), [`response-cache`](plugins/response-cache), [`cors`](plugins/cors), [`correlation-id`](plugins/correlation-id), [`prometheus`](plugins/prometheus), [`ip-restriction`](plugins/ip-restriction), [`geoip`](plugins/geoip) to allow or deny countries, [`request-size-limiting`](plugins/request-size-limiting), [`request-transformer`](plugins/request-transformer), [`response-transformer`](plugins/response-transformer), [`data-mapper`](plugins/data-mapper), [`http-log`](plugins/http-log), [`fluent-bit`](plugins/fluent-bit), [`opentelemetry`](plugins/opentelemetry), [`mock`](plugins/mock) | Shared secrets for JWT |
| Web application firewall | [`waf`](plugins/waf), with the OWASP Core Rule Set: detection or blocking by route, exceptions by rule and field, attacks of the last day in the portal | Inspection of the answers |
| Bans | [`ban`](plugins/ban): the addresses that attack, or pass their limits, again and again are refused for a while, on every gateway, with the opinion of AbuseIPDB if you want it. List of the bans in the portal, to lift them | |
| Security events | [`siem`](plugins/siem): attacks and refused accesses sent to Splunk, Datadog or another SIEM, in the format OCSF. The control plane sends the sign-ins, the audit log and the problems | |
| Under attack | [`under-attack`](plugins/under-attack): for the time of an attack, the clients with a key pass as usual, and the others are slowed down or refused. It stops by itself, even without the control plane | |
| AI agents | APIs offered as MCP tools, from an OpenAPI document, with an interface for their answers (MCP Apps) | Your own interfaces |
| Services of others | [`upstream-auth`](plugins/upstream-auth): your clients call a SaaS with their own key, and the gateway presents its API token, its password or its OAuth 2.0 token | An account of the service for each person |
| LLM gateway | [`llm-proxy`](plugins/llm-proxy) for OpenAI, Anthropic, Mistral, Gemini, Ollama and compatible services, with nothing else to write, [`token-budget`](plugins/token-budget) by consumer, with the consumption in an API, [`agent-guard`](plugins/agent-guard) against loops, [`llm-cache`](plugins/llm-cache) for the calls that come back, [`semantic-cache`](plugins/semantic-cache) for the questions that come back in other words, another provider when one fails | Masking of secrets |
| Costs | [`pricing`](plugins/pricing): a price for each call and for the tokens of the models, by service, route or consumer, what each month cost, in the portal, in an API and as a CSV file, and a budget by month, for an API or for each consumer, that warns or refuses the calls | |
| Kubernetes | Helm chart, gateways identified by their pod, `Ingress` objects with their certificates, from the workspace that they fill | Gateway API |
| Quotas | Per consumer, address, header or route, on each gateway or shared between them | Redis Cluster |
| HTTPS | Certificates by host, from files, given to a workspace or obtained from Let's Encrypt, renewed without restart | Wildcards from Let's Encrypt |
| Administration | Portal with accounts, REST API, workspaces, declarative files, state and version of the gateways, map of the infrastructure with the status of the services, clusters that receive only their workspaces, users with a role by workspace, hosts reserved for a workspace, plugins allowed in a workspace, audit log, single sign-on, second factor, detection of the problems, sent by email, public status pages, and MCP server for the agents that watch | |

## Settings

Gateway:

| Variable | Default | Meaning |
| --- | --- | --- |
| `SOAIG_CONTROL_PLANE` | | Address of the control plane, such as `control-plane:8005` |
| `SOAIG_TOKEN_FILE` | | Token of the Kubernetes pod, presented to the control plane in place of a certificate |
| `SOAIG_JOIN_TOKEN` | | Token that gives the gateway its certificate, when it has none |
| `SOAIG_JOIN_TOKEN_FILE` | | File that holds this token, written by the control plane of the same machine |
| `SOAIG_CLUSTER` | | Cluster of this gateway. Its certificate or its service account must prove it. Not needed with a token |
| `SOAIG_CONFIG` | | Declarative file, to run without control plane. Read at startup |
| `SOAIG_PLUGINS` | `bundled,installed` | Plugins that may run: `bundled` for those of the image, `installed` for those that the control plane installs, `uploaded` for those that an administrator [sent as a file](#try-your-own-plugin) and nobody signed, or names, such as `bundled,my-plugin`. Your own are read in `/etc/soaig/plugins/<name>`. One with the name of an official plugin replaces it, even with an older version: update the plugins that you installed when you update Soaig |
| `SOAIG_TLS_CERTIFICATE`, `SOAIG_TLS_KEY` | | Files of the default public certificate |
| `SOAIG_HTTPS` | `on` with a default certificate, else `off` | Opens the port 8443. Without a default certificate, a host that has none receives one that no client trusts |
| `SOAIG_CERTIFICATES_DIR` | | Certificates by host: `<name>/tls.crt` and `<name>/tls.key`. Changes are applied within 10 seconds |
| `SOAIG_TLS_MIN_VERSION` | `1.2` | Oldest version of TLS that clients may use: `1.2` or `1.3`. TLS 1.0 and 1.1 are always refused |
| `SOAIG_TLS_CIPHERS` | the ["intermediate"](https://docs.tlsref.org/server-side-tls.html) ones | Only ciphers that clients may use, with their OpenSSL names, such as `TLS_AES_256_GCM_SHA384,ECDHE-RSA-AES256-GCM-SHA384`. At least one for each version of TLS that is allowed. The gateway does not start with an unknown or weak one |
| `SOAIG_SECRETS_DIR` | | Keys that plugins present to other services: `<workspace>/<name>`. Changes are applied within 10 seconds |
| `SOAIG_GEOIP_DATABASE` | the one of the installed plugin, else of the image | Countries of the addresses, for the plugin [`geoip`](plugins/geoip): a file in the MaxMind DB format. Changes are applied within a minute |
| `SOAIG_TRUSTED_PROXIES` | | Load balancers in front, such as `10.0.0.0/8`, whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed. They must replace the `X-Forwarded-Proto` of the client |
| `SOAIG_REDIS_URL` | | Redis or Valkey for shared quotas, bans and answers of models, such as `rediss://user:password@redis:6379/0` |
| `SOAIG_WORKERS` | `auto` | Worker processes. Set it when the container has a CPU limit |
| `SOAIG_WORKER_CONNECTIONS` | `16384` | Connections that each worker can hold, with clients and with services |
| `SOAIG_UPSTREAM_KEEPALIVE` | `1024` | Idle connections to your APIs that each worker keeps |
| `SOAIG_MAX_BODY_SIZE` | `10m` | Largest request body of a service without `max_body_size` |
| `SOAIG_BODY_SIZE_CEILING` | `100m` | Largest `max_body_size` that this gateway applies. A body sent without its length is stored up to there before it is refused. A gRPC call only meets it when it announces its length |
| `SOAIG_CACHE_SIZE` | `64m` | Memory for the answers that the plugins `response-cache`, `llm-cache` and `semantic-cache` keep |
| `SOAIG_COUNTERS_SIZE` | `64m` | Memory for the counters, such as those of the quotas |
| `SOAIG_METRICS_SIZE` | `16m` | Memory for the metrics |
| `SOAIG_ACCESS_LOG` | `on` | JSON access log on the standard output. A line can come up to a second after its request |
| `SOAIG_LOG_LEVEL` | `notice` | Least serious messages of the error log: `debug`, `info`, `notice`, `warn`, `error` or `crit` |
| `SOAIG_HTTP_PORT`, `SOAIG_HTTPS_PORT`, `SOAIG_STATUS_PORT` | `8000`, `8443`, `8100` | Ports. The status port serves `/health`, `/ready`, `/status` and `/metrics`: keep it private |

Control plane:

| Variable | Default | Meaning |
| --- | --- | --- |
| `SOAIG_DATABASE_URL` | required | PostgreSQL address |
| `SOAIG_ADMIN_TOKEN` | none | Token that opens everything, for scripts, 32 characters or more. People use an account: see [the first administrator](#create-the-first-administrator) |
| `SOAIG_ADMIN_LISTEN`, `SOAIG_SYNC_LISTEN` | `:8001`, `:8005` | Admin API and gateway channel |
| `SOAIG_ADMIN_TLS_LISTEN` | | Address where the Admin API and the portal also listen in HTTPS, such as `:8443`, with the certificate that the gateways check: a client needs its `ca.crt`, and calls it by one of its names: `soaig-control-plane` when the control plane created its keys |
| `SOAIG_JOIN_TOKEN_FILE` | | File where the control plane writes a token for the gateways of the same machine, such as `/etc/soaig/join/token`. Whoever reads it can add a gateway |
| `SOAIG_ADMIN_ALLOWED_IPS` | | Addresses and ranges that may reach the Admin API and the portal, such as `10.0.0.0/8,192.0.2.7`. The status pages stay open. Everyone without it |
| `SOAIG_ADMIN_TRUSTED_PROXIES` | | Proxies in front of the Admin API, whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed |
| `SOAIG_OIDC_ISSUER` | | Address of the OpenID Connect provider. Without it, people sign in with a password |
| `SOAIG_OIDC_CLIENT_ID`, `SOAIG_OIDC_CLIENT_SECRET` | | What the provider gave you for Soaig. Required with an issuer |
| `SOAIG_PUBLIC_URL` | | Address of the control plane in the browsers, in HTTPS. Required with an issuer, and to let people create their account. The emails link to it |
| `SOAIG_OIDC_NAME` | `SSO` | Name of the provider on the button of the portal |
| `SOAIG_OIDC_GROUPS_CLAIM` | `groups` | Field of the identity token that lists the groups |
| `SOAIG_PLUGINS_DIR` | | Folder with the schemas of your own plugins. Give it the same plugins as the gateways |
| `SOAIG_MARKETPLACE` | the one of Soaig | Where administrators install plugins from: address of a catalog, or folder that holds it with the packages, for a network without access to the Internet. `off` installs nothing |
| `SOAIG_PORTAL` | `on` | Admin portal under `/portal/`. `off` disables it |
| `SOAIG_ACME_DIRECTORY` | the one of Let's Encrypt | Address, in HTTPS, of the authority that signs the automatic certificates of the workspaces, with ACME. Never called when no workspace asks for them |
| `SOAIG_UPDATE_CHECK` | `on` | Asks GitHub once a day for the last release of Soaig, and the portal announces a newer one. The request says nothing of your installation. `off` never asks |
| `SOAIG_MONITORING` | `off` | Looks for problems every 10 seconds, for `/v1/problems` and `/metrics` |
| `SOAIG_MCP` | `off` | Opens `/mcp` to AI agents, to read only. Also turns `SOAIG_MONITORING` on |
| `SOAIG_SMTP_SERVER` | | Server that sends the problems, the sign-up links and the sign-in codes by email, such as `smtp.example.com:587`. Also turns `SOAIG_MONITORING` on |
| `SOAIG_SMTP_FROM` | | Address that sends them. Required with a server |
| `SOAIG_SMTP_USERNAME`, `SOAIG_SMTP_PASSWORD` | | Account on this server, if it asks for one |
| `SOAIG_SMTP_TLS` | `on` | `off` accepts a server without TLS, and no password |
| `SOAIG_SIEM_URL` | | Address that receives the security events: who signs in, who changes something, and the problems. Also turns `SOAIG_MONITORING` on |
| `SOAIG_SIEM_FORMAT` | `json` | `json` for a JSON array, `splunk` or `datadog` |
| `SOAIG_SIEM_TOKEN` | | Token of the receiver |
| `SOAIG_SIEM_HEADER_NAME`, `SOAIG_SIEM_SCHEME` | | Header of the token and word before it, when the ones of the format do not fit. The scheme `none` is for the token alone |
| `SOAIG_KUBERNETES_SERVICE_ACCOUNTS` | | Accounts whose pods may connect without a certificate, such as `soaig:soaig-gateway`. Without it, the `service_accounts` of the clusters have no effect |
| `SOAIG_KUBERNETES_WORKSPACES` | | Workspace that the controller of the Ingress objects manages, by account, such as `soaig:soaig-ingress=kubernetes`. It is created if it does not exist |

Both read `SOAIG_MARKETPLACE_KEYS`: files with the public keys of other marketplaces than the one of Soaig, separated by commas. Give them to every gateway before you install a plugin of another marketplace: a gateway that does not have the key refuses every new configuration. Whoever holds one of these keys can run code in your gateways.

An administrator reads the active settings of the control plane and of every gateway with `GET /v1/settings`. The secrets are never there, only whether they are set.

Both read their certificates in `SOAIG_TLS_DIR` (`/etc/soaig/tls`). A new control plane creates its own there, and a gateway with a token does not need this folder. Otherwise, `soaigctl certs` creates them, or `soaigctl kubernetes-certs` in a cluster. They last 365 days, or the number given with `--days`, from 1 to 3650, and never longer than their authority, which lasts ten years. At half of their life, the control plane renews its own certificate and the ones of the gateways, which keep them in `/var/lib/soaig`: there is nothing to do. It needs `ca.key` in its folder, which `soaigctl certs` writes there: run it once more, with the same options, for an older installation that has no such file. Protect this folder, whoever reads it can create gateways. The certificate that you gave to a gateway still ends. With `SOAIG_MONITORING=on`, a problem of severity `info` says so: the gateway works, but needs a new certificate if it loses `/var/lib/soaig`. Without `ca.key`, run the command again before the end, and copy the new `tls.crt` and `tls.key`. The same goes for a gateway without token that was stopped until its certificate ended. The port 8001 of the Admin API and of the portal speaks plain HTTP: keep it on a private network or behind a TLS proxy.

## Work on Soaig

`./start.sh` mounts the sources: a change to a Lua or Go file is applied within seconds. `./start.sh test` runs the linters, the unit tests, the integration tests, and the tests that break parts of the stack.

The [development guide](docs/development.md) has a tour of the code, the tests, the Git hooks and the conventions.

To write a plugin, start from [soaig-plugin-template](https://github.com/soaig-org/soaig-plugin-template). To contribute, read the [guide](https://github.com/soaig-org/.github/blob/main/CONTRIBUTING.md). To report a vulnerability, follow the [security policy](https://github.com/soaig-org/.github/blob/main/SECURITY.md).

## License

[Apache 2.0](LICENSE). [`THIRD_PARTY.md`](THIRD_PARTY.md) lists the dependencies and their licenses, all compatible with it.
